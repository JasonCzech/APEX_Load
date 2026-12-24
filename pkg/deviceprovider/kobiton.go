package deviceprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Kobiton's documented cloud host; the API answers on the hub's.
const kobitonAPI = "https://api.kobiton.com/v1"

var kobitonHubs = []string{"api.kobiton.com"}

// kobitonRuntimes are the kobiton:runtime values: xium, the default, is
// Kobiton's own server and the only one its documentation gives device
// metrics and network capture for; the others are plain Appium.
var kobitonRuntimes = []string{"xium", "appium", "appium2", "appium3", "appium4"}

var kobitonOptions = map[string]optionSpec{
	"device":       {kind: optionText},
	"os_version":   {kind: optionText},
	"device_group": {kind: optionChoice, choices: []string{"ANY", "ORGANIZATION", "KOBITON"}},
	"runtime":      {kind: optionChoice, choices: kobitonRuntimes},
	"name":         {kind: optionText},
	"description":  {kind: optionText},
}

// kobitonAppRef is an app, or one version of it, in the Kobiton store. It is
// sent as appium:app; the documentation also shows kobiton:app.
var kobitonAppRef = regexp.MustCompile(`^kobiton-store:v?[0-9]+$`)

// kobiton opens sessions on the Kobiton cloud.
type kobiton struct{}

func (kobiton) Name() string { return Kobiton }

func (kobiton) ValidateOptions(options map[string]any) error {
	return checkOptions(Kobiton, options, kobitonOptions)
}

// Plan adds the options as capabilities, prefixed as Kobiton's Appium 2
// page says; the script's own capabilities win.
func (p kobiton) Plan(request SessionRequest) (SessionPlan, error) {
	if err := p.ValidateOptions(request.Options); err != nil {
		return SessionPlan{}, err
	}
	request, err := request.onDevice(Kobiton)
	if err != nil {
		return SessionPlan{}, err
	}
	if err := checkHub(Kobiton, request.ServerURL, kobitonHubs); err != nil {
		return SessionPlan{}, err
	}
	if err := checkAppRef(Kobiton, request.App.Ref, kobitonAppRef, "kobiton-store:<app id> or kobiton-store:v<version id>"); err != nil {
		return SessionPlan{}, err
	}
	defaults := MergeCapabilities(planApp(request), nil)
	for option, name := range map[string]string{
		"device":       "appium:deviceName",
		"os_version":   "appium:platformVersion",
		"device_group": "kobiton:deviceGroup",
		"runtime":      "kobiton:runtime",
		"name":         "kobiton:sessionName",
		"description":  "kobiton:sessionDescription",
	} {
		text := optionString(request.Options, option)
		if spec := kobitonOptions[option]; spec.kind == optionChoice && text != "" && !templated(text) {
			text = choice(spec.choices, text)
		}
		if bare, isAppium := strings.CutPrefix(name, "appium:"); isAppium {
			if _, written := writtenCapability(request.Capabilities, bare); written {
				continue
			}
		}
		if text != "" {
			defaults[name] = text
		}
	}
	capabilities := MergeCapabilities(defaults, request.Capabilities)
	runtime, _ := capabilities["kobiton:runtime"].(string)
	_, hasAutomation := writtenCapability(capabilities, "automationName")
	if runtime = strings.ToLower(strings.TrimSpace(runtime)); strings.HasPrefix(runtime, "appium") && !hasAutomation {
		return SessionPlan{}, fmt.Errorf("kobiton runtime %s needs capability appium:automationName (UIAutomator2 or XCUITest)", runtime)
	}
	if private, _ := switchValue(capabilities["kobiton:privateMode"]); private && request.Video {
		return SessionPlan{}, errors.New("kobiton does not record a session in private mode (capability kobiton:privateMode), but config.appium.evidence.video keeps its recording: change one of them")
	}
	return SessionPlan{ServerURL: request.ServerURL, Capabilities: capabilities}, nil
}

// Describe names the session by the kobitonSessionId capability Kobiton
// answers with; its WebDriver session id is not the one its API uses.
func (kobiton) Describe(_ string, returned map[string]any) SessionRecord {
	record := DescribeDevice(returned)
	record.Provider = Kobiton
	for _, key := range []string{"kobitonSessionId", "kobiton:kobitonSessionId", "appium:kobitonSessionId"} {
		if record.ProviderRef = sessionID(returned[key]); record.ProviderRef != "" {
			break
		}
	}
	return record
}

// AllowsShell: Kobiton documents mobile: shell on every device, with some
// commands blocked; a blocked source is dropped when probed.
func (kobiton) AllowsShell() bool { return true }

func (kobiton) Bind(request SessionRequest, policyHosts []string) (Provider, error) {
	client, err := newEvidenceClient(kobitonAPI, request.ServerURL, policyHosts)
	if err != nil {
		return nil, err
	}
	return kobitonSessions{client: client}, nil
}

// kobitonSessions is kobiton bound to a run's account.
type kobitonSessions struct {
	kobiton
	client *evidenceClient
}

// kobitonSession is the part of GET sessions/{id} the adapter reads. The
// device's name and udid are in the same object and are not read.
type kobitonSession struct {
	State         string `json:"state"`
	EndedAt       string `json:"endedAt"`
	ExecutionData struct {
		Actual struct {
			ModelName       string `json:"modelName"`
			PlatformVersion string `json:"platformVersion"`
		} `json:"actual"`
	} `json:"executionData"`
	Video struct {
		Path     string `json:"path"`
		Disabled bool   `json:"sessionVideoCapturingDisabled"`
	} `json:"video"`
}

func (p kobitonSessions) session(ctx context.Context, record SessionRecord) (kobitonSession, error) {
	var answer kobitonSession
	if record.ProviderRef == "" {
		return answer, errors.New("kobiton did not name the session")
	}
	err := p.client.getJSON(ctx, "/sessions/"+url.PathEscape(record.ProviderRef), &answer)
	return answer, err
}

// CompleteRecord adds the device model and OS version where the session's
// own answer named none. Kobiton's API gives no dashboard link.
func (p kobitonSessions) CompleteRecord(ctx context.Context, record SessionRecord) (SessionRecord, error) {
	answer, err := p.session(ctx, record)
	if err != nil {
		return record, err
	}
	return record.fillDevice(answer.ExecutionData.Actual.ModelName, answer.ExecutionData.Actual.PlatformVersion), nil
}

// SessionVideo downloads the session's recording once it has ended and
// Kobiton lists one. The link lasts two hours, so each ask reads a new one.
func (p kobitonSessions) SessionVideo(ctx context.Context, record SessionRecord, w io.Writer, limit int64) (int64, error) {
	answer, err := p.session(ctx, record)
	switch {
	case err != nil:
		return 0, err
	case answer.Video.Disabled:
		return 0, errors.New("kobiton did not record the session")
	case strings.TrimSpace(answer.EndedAt) == "", strings.TrimSpace(answer.Video.Path) == "":
		return 0, ErrArtifactNotReady
	}
	return p.client.download(ctx, answer.Video.Path, w, limit)
}

// Parsing an uploaded app is asked about every kobitonParsingPoll, for at
// most kobitonParsingTimeout.
var (
	kobitonParsingPoll    = 3 * time.Second
	kobitonParsingTimeout = 5 * time.Minute
)

// UploadApp puts the file in the Kobiton store and waits until Kobiton has
// parsed it: a session cannot open the version before.
func (p kobitonSessions) UploadApp(ctx context.Context, file AppFile) (string, error) {
	if err := checkAppFile(file); err != nil {
		return "", err
	}
	var slot struct {
		AppPath string `json:"app_path"`
		URL     string `json:"url"`
	}
	if err := p.client.postJSON(ctx, p.v2("/v2/apps/upload-url"), map[string]any{"file_name": file.Name}, &slot); err != nil {
		return "", err
	}
	if slot.AppPath == "" || slot.URL == "" {
		return "", errors.New("the device provider gave no place to upload the app to")
	}
	if err := p.client.putFile(ctx, slot.URL, http.Header{"X-Amz-Tagging": {"unsaved=true"}}, file); err != nil {
		return "", err
	}
	var created struct {
		VersionID any `json:"version_id"`
	}
	if err := p.client.postJSON(ctx, p.v2("/v2/apps"), map[string]any{"file_name": file.Name, "app_path": slot.AppPath}, &created); err != nil {
		return "", err
	}
	version := sessionID(created.VersionID)
	ref := "kobiton-store:v" + version
	if !kobitonAppRef.MatchString(ref) {
		return "", errors.New("the upload was accepted, but its answer names no app version")
	}
	return ref, p.awaitParsed(ctx, version)
}

// v2 is a path of the API's second version, on the host of the first.
func (p kobitonSessions) v2(path string) *url.URL {
	return p.client.api.ResolveReference(&url.URL{Path: path})
}

func (p kobitonSessions) awaitParsed(ctx context.Context, version string) error {
	ctx, cancel := context.WithTimeout(ctx, kobitonParsingTimeout)
	defer cancel()
	target := p.v2("/v2/apps/parsing-status")
	target.RawQuery = url.Values{"appVersionId": {version}}.Encode()
	for {
		// The documentation names the values, not the field that holds them;
		// the other field may hold something else, such as an HTTP status.
		var answer struct {
			State  any `json:"state"`
			Status any `json:"status"`
		}
		err := p.client.getJSONFrom(ctx, target, &answer)
		if err != nil && !errors.Is(err, ErrArtifactNotReady) {
			return err
		}
		said := func(want string) bool {
			for _, field := range []any{answer.State, answer.Status} {
				if text, _ := field.(string); strings.EqualFold(strings.TrimSpace(text), want) {
					return true
				}
			}
			return false
		}
		switch {
		case said("FAILURE_PARSING"):
			return errors.New("kobiton could not parse the app file")
		case said("OK") && !said("PARSING"):
			return nil
		}
		timer := time.NewTimer(kobitonParsingPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("kobiton was still parsing the app after %s", kobitonParsingTimeout)
			}
			return ctx.Err()
		case <-timer.C:
		}
	}
}
