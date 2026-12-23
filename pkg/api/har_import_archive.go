package api

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/convert/har"
	"github.com/jasonczech/apexload/pkg/internal/archiveingest"
)

// harArchiveMaxEntries bounds the ZIP directory a HAR upload may carry. A
// zipped capture holds one .har file, plus the folders and OS metadata a
// desktop zip tool adds.
const harArchiveMaxEntries = 64

// zipLocalFileMagic and zipEmptyArchiveMagic start every ZIP file. A HAR is
// JSON, so it can never begin with either.
var (
	zipLocalFileMagic    = []byte("PK\x03\x04")
	zipEmptyArchiveMagic = []byte("PK\x05\x06")
)

// isZIPUpload reports whether an uploaded HAR is a ZIP archive, judged by its
// leading bytes rather than its filename so a renamed archive is still read.
func isZIPUpload(data []byte) bool {
	return bytes.HasPrefix(data, zipLocalFileMagic) || bytes.HasPrefix(data, zipEmptyArchiveMagic)
}

// unwrapHARArchive returns the HAR inside a zipped upload, or data unchanged
// when it is not a ZIP. The archive must hold exactly one .har file; the
// decompressed capture is held to the same limit as an uploaded HAR.
func unwrapHARArchive(data []byte) ([]byte, error) {
	primary, _, err := unwrapHARArchiveUpload(data, false)
	return primary, err
}

// unwrapHARArchiveUpload returns the HAR capture(s) inside a zipped upload, or
// data unchanged when it is not a ZIP. When allowPair is true, a 2-HAR ZIP
// unpacks into (primary, secondary) sorted deterministically by entry path
// under a combined 2 * harImportMaxFileBytes decompression budget.
func unwrapHARArchiveUpload(data []byte, allowPair bool) ([]byte, []byte, error) {
	maxTotalBytes := harImportMaxFileBytes
	if allowPair {
		maxTotalBytes = 2 * harImportMaxFileBytes
	}
	return unwrapHARArchiveWithin(data, allowPair, maxTotalBytes)
}

// unwrapHARArchiveWithin is unwrapHARArchiveUpload with its decompression
// budget given: every entry of the archive, not only the capture, counts
// against maxTotalBytes.
func unwrapHARArchiveWithin(data []byte, allowPair bool, maxTotalBytes int64) ([]byte, []byte, error) {
	if !isZIPUpload(data) {
		return data, nil, nil
	}
	files, err := archiveingest.ReadZIP(data, archiveingest.Options{Limits: archiveingest.Limits{
		MaxEntries:    harArchiveMaxEntries,
		MaxEntryBytes: min(harImportMaxFileBytes, maxTotalBytes),
		MaxTotalBytes: maxTotalBytes,
	}})
	if err != nil {
		if errors.Is(err, archiveingest.ErrLimitExceeded) {
			return nil, nil, &harArchiveLimitError{maxBytes: maxTotalBytes, err: err}
		}
		return nil, nil, fmt.Errorf("read zipped HAR: %w", err)
	}
	var captures []archiveingest.File
	for _, file := range files {
		if strings.EqualFold(archiveingest.LogicalExt(file.Name), ".har") {
			captures = append(captures, file)
		}
	}
	sort.Slice(captures, func(i, j int) bool {
		leftLower := strings.ToLower(captures[i].Name)
		rightLower := strings.ToLower(captures[j].Name)
		if leftLower != rightLower {
			return leftLower < rightLower
		}
		return captures[i].Name < captures[j].Name
	})
	switch {
	case len(captures) == 1:
		return captures[0].Data, nil, nil
	case len(captures) == 2 && allowPair:
		return captures[0].Data, captures[1].Data, nil
	case len(captures) == 0:
		return nil, nil, errors.New("the ZIP archive contains no .har file")
	default:
		names := make([]string, 0, len(captures))
		for _, capture := range captures {
			names = append(names, capture.Name)
		}
		sort.Strings(names)
		if allowPair {
			return nil, nil, fmt.Errorf("the ZIP archive contains %d .har files (%s); zip one or two captures per import", len(names), strings.Join(names, ", "))
		}
		return nil, nil, fmt.Errorf("the ZIP archive contains %d .har files (%s); zip one capture per import", len(names), strings.Join(names, ", "))
	}
}

// harArchiveLimitError is a zipped HAR refused by the size, entry-count or
// compression-ratio bounds rather than for being malformed.
type harArchiveLimitError struct {
	maxBytes int64
	err      error
}

func (e *harArchiveLimitError) Error() string {
	limitBytes := e.maxBytes
	if limitBytes <= 0 {
		limitBytes = harImportMaxFileBytes
	}
	return fmt.Sprintf("zipped HAR exceeds the import limit of %d MiB decompressed: %v", limitBytes>>20, e.err)
}

func (e *harArchiveLimitError) Unwrap() error { return e.err }

// unwrapHARImportArchives replaces a zipped baseline capture (or a 2-HAR
// baseline+comparison archive when allowPair is true) in an import request with
// the HAR bytes it holds. On failure it writes the response and returns false.
func unwrapHARImportArchives(w http.ResponseWriter, req *harImportRequest, allowPair bool) (pairedFromArchive bool, ok bool) {
	if len(req.Data) == 0 {
		return false, true
	}
	primary, secondary, err := unwrapHARArchiveUpload(req.Data, allowPair)
	if err != nil {
		status := http.StatusBadRequest
		var limitErr *harArchiveLimitError
		if errors.As(err, &limitErr) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, "HAR upload: "+err.Error())
		return false, false
	}
	req.Data = primary
	if len(secondary) > 0 {
		req.SecondaryData = secondary
		req.Opts.ArtifactMode = normalizeHARArtifactMode(req.Opts.ArtifactMode, true)
		return true, true
	}
	return false, true
}

// mergeHARImportFiles merges the captures of a multi-file HAR import into
// req.Data. Each file is unzipped (a zip of one capture only) and, when it is
// truncated, salvaged or refused on its own, so an error names the file. The
// files share one capture's limit, unzipped: each archive is decompressed
// within what the files before it left. On success the source name becomes
// "<first> and N more.har" and req.Merge reports the files. A comparison HAR
// that, unzipped and salvaged as the comparison job will, is one of the files
// unzipped and salvaged is marked for the duplicate-pair note.
func mergeHARImportFiles(w http.ResponseWriter, req *harImportRequest) bool {
	uploads := append([]importUploadFile{{Filename: req.Opts.SourceFileName, Data: req.Data}}, req.extraFiles...)
	req.Data, req.extraFiles = nil, nil
	var comparison []byte
	if len(req.SecondaryData) > 0 {
		comparison = unwrappedHARComparison(req.SecondaryData, req.Opts.SalvageTruncated)
	}
	inputs := make([]har.MergeInput, 0, len(uploads))
	names := make([]string, 0, len(uploads))
	var total int64
	for i, upload := range uploads {
		name := upload.Filename
		if strings.TrimSpace(name) == "" {
			name = fmt.Sprintf("file %d", i+1)
		}
		uploads[i].Data = nil
		remaining := harImportMaxFileBytes - total
		if remaining <= 0 && isZIPUpload(upload.Data) {
			// A zero budget would read as the archive reader's defaults.
			importUploadTooLarge(w, "the HAR files together (unzipped)", harImportMaxFileBytes)
			return false
		}
		data, _, err := unwrapHARArchiveWithin(upload.Data, false, remaining)
		if err != nil {
			status := http.StatusBadRequest
			var limitErr *harArchiveLimitError
			if errors.As(err, &limitErr) {
				status = http.StatusRequestEntityTooLarge
				if remaining < harImportMaxFileBytes {
					err = fmt.Errorf("%w (the files share one %d MiB budget, unzipped, and %d MiB of it was left for this one)", err, harImportMaxFileBytes>>20, remaining>>20)
				}
			}
			writeError(w, status, fmt.Sprintf("HAR upload %q: %s", name, err.Error()))
			return false
		}
		total += int64(len(data))
		if total > harImportMaxFileBytes {
			importUploadTooLarge(w, "the HAR files together (unzipped)", harImportMaxFileBytes)
			return false
		}
		if salvaged, report, truncated := har.SalvageTruncated(data); truncated {
			if req.Opts.SalvageTruncated == nil || !*req.Opts.SalvageTruncated {
				writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("conversion failed: HAR file %q: %s", name, report.Hint()))
				return false
			}
			data = salvaged
			req.FileSalvages = append(req.FileSalvages, fmt.Sprintf("HAR file %q: %s", name, report.Warning()))
		}
		if req.comparisonDuplicatesFile == "" && len(comparison) > 0 && identicalHARComparisonPayload(data, comparison) {
			req.comparisonDuplicatesFile = name
		}
		inputs = append(inputs, har.MergeInput{Name: name, Data: data})
		names = append(names, name)
	}
	merged, report, err := har.MergeHARs(inputs)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "conversion failed: "+err.Error())
		return false
	}
	req.Data = merged
	req.Merge = &report
	req.Opts.SourceFileName = har.MergeSourceName(names)
	return true
}

// unwrappedHARComparison is a comparison HAR unzipped and, when truncated and
// salvageTruncated allows it, salvaged, the way prepareHARComparison prepares
// it, for comparing with the merged captures. A comparison that cannot be
// unzipped is returned as sent: the comparison job reports its error.
func unwrappedHARComparison(data []byte, salvageTruncated *bool) []byte {
	unwrapped, err := unwrapHARArchive(data)
	if err != nil {
		return data
	}
	if salvaged, _, truncated := har.SalvageTruncated(unwrapped); truncated && salvageTruncated != nil && *salvageTruncated {
		return salvaged
	}
	return unwrapped
}
