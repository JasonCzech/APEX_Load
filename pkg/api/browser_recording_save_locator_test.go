package api

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBrowserRecordingSaveLocatorsLeaveAppSettings (R11): the save locator is
// a browser_recording_save_locators row, so no production source still names
// the per-recording app_settings key family it replaced — including the
// database browser's visible-prefix policy in pkg/storage/schemacatalog.
func TestBrowserRecordingSaveLocatorsLeaveAppSettings(t *testing.T) {
	const family = "import.browser_recorder.locator"
	scanned := 0
	for _, root := range []string{".", "../storage", "../recordbridge"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := entry.Name()
			if entry.IsDir() {
				if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			if strings.Contains(string(source), family) {
				t.Errorf("%s still names the retired app_settings family %q", path, family)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned == 0 {
		t.Fatal("scanned no source files")
	}
}
