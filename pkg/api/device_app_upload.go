package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// A script may name an uploaded app file (config.appium.app.file) for its
// device cloud. The controller sends the file while it prepares the run, so
// the sessions open one build and the generators never hold the file. The
// reference the cloud answers stays with the run's group (TestGroup.DeviceApp)
// and replaces the file in the script the engine or the generators get; the
// group's own script keeps the file, since a shakeout pass or a preparation
// vouched for it as it was written.

// handleUploadDeviceApp stores a mobile app (.apk or .ipa) for the script
// that names it in config.appium.app.file. The file reaches the device
// cloud only when a run or debug session of such a script is prepared.
func (s *Server) handleUploadDeviceApp(w http.ResponseWriter, r *http.Request) {
	upload, ok := s.receiveImportArchive(w, r, importArchiveKind{
		noun: "app", defaultName: "app", contentType: "application/octet-stream", maxBytes: fileasset.MaxAppBytes,
		checkName: func(fileName string) error {
			if deviceprovider.AppFileExtension(fileName) == "" {
				return errors.New("upload an Android .apk or an iOS .ipa file")
			}
			return nil
		},
	})
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, upload)
}

// DeviceAppUpload is an app file a run sent to its device cloud.
type DeviceAppUpload struct {
	Provider string `json:"provider"`
	// Ref is the provider's reference to the uploaded app.
	Ref string `json:"ref"`
	// SHA256 is the uploaded file's digest.
	SHA256 string `json:"sha256"`
	// Account is a keyed digest of the provider account that holds the
	// upload (deviceAppAccountDigest); readers of the run do not get it.
	Account string `json:"account,omitempty" openapi:"-"`
}

// deviceAppKey is what one upload serves: a project's file in one provider
// account (deviceAppAccountDigest).
type deviceAppKey struct {
	provider, account, project, sha256 string
}

// deviceAppRequest is one script's app file and where it goes.
type deviceAppRequest struct {
	key deviceAppKey
	// credential is a keyed digest of the server URL with its access key,
	// which other scripts of the same account may have in another version.
	credential string
	file       dsl.AppiumAppFile
	uploader   deviceprovider.AppUploader
}

// deviceAppJob is one group whose sessions open an app file.
type deviceAppJob struct {
	index    int
	group    string
	script   *dsl.Script
	project  string
	resolver engine.SecretResolver
	// kept is the upload the group already has.
	kept *DeviceAppUpload
}

// bindDeviceAppUploader returns the provider's uploader for a session
// request (tests put a fake in its place).
var bindDeviceAppUploader = func(name string, request deviceprovider.SessionRequest, policyHosts []string) (deviceprovider.AppUploader, error) {
	provider, err := deviceprovider.Lookup(name)
	if err != nil {
		return nil, err
	}
	// Plan refuses a server URL that is not the cloud's own hub, whose user
	// info must not be sent to the cloud.
	if _, err := provider.Plan(request); err != nil {
		return nil, err
	}
	if binder, ok := provider.(deviceprovider.Binder); ok {
		if provider, err = binder.Bind(request, policyHosts); err != nil {
			return nil, err
		}
	}
	uploader, ok := provider.(deviceprovider.AppUploader)
	if !ok {
		return nil, fmt.Errorf("the %s device provider takes no app uploads", provider.Name())
	}
	return uploader, nil
}

// deviceAppFile is the app file a script opens its device sessions with.
func deviceAppFile(script *dsl.Script) (dsl.AppiumAppFile, bool) {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") {
		return dsl.AppiumAppFile{}, false
	}
	file := script.Config.Appium.App.File
	return file, !file.IsZero()
}

// deviceAppSource is what decides where a script's app file goes, as the
// script writes it: references stay unresolved.
type deviceAppSource struct {
	provider, serverURL string
	file                dsl.AppiumAppFile
}

func scriptDeviceAppSource(script *dsl.Script) deviceAppSource {
	file, has := deviceAppFile(script)
	if !has {
		return deviceAppSource{}
	}
	return deviceAppSource{provider: deviceAppProvider(script), serverURL: strings.TrimSpace(script.Config.Appium.ServerURL), file: file}
}

// deviceAppForReaders is a group's upload without its account.
func deviceAppForReaders(upload *DeviceAppUpload) *DeviceAppUpload {
	if upload == nil {
		return nil
	}
	shown := *upload
	shown.Account = ""
	return &shown
}

func deviceAppProvider(script *dsl.Script) string {
	return strings.ToLower(strings.TrimSpace(script.Config.Appium.Provider.Name))
}

// uploadedDeviceAppFits reports whether upload is the script's app file in
// the provider the script names. Its account needs the script's secrets and
// is compared only where an upload is prepared (uploadRunDeviceApp).
func uploadedDeviceAppFits(script *dsl.Script, upload *DeviceAppUpload) bool {
	file, has := deviceAppFile(script)
	return has && upload != nil && upload.SHA256 == file.SHA256 && upload.Provider == deviceAppProvider(script)
}

// withUploadedDeviceApp returns the script with its app file replaced by
// the uploaded reference. The script itself is not changed.
func withUploadedDeviceApp(script *dsl.Script, upload *DeviceAppUpload) *dsl.Script {
	if !uploadedDeviceAppFits(script, upload) {
		return script
	}
	shipped := *script
	shipped.Config.Appium.App.Ref, shipped.Config.Appium.App.File = upload.Ref, dsl.AppiumAppFile{}
	return &shipped
}

// shippedScript is the group's compiled script as the engine or a generator
// gets it.
func (group TestGroup) shippedScript() *dsl.Script {
	return withUploadedDeviceApp(group.script, group.DeviceApp)
}

// deviceAppUploadsLocked is the run's uploaded apps by group name. Caller
// holds tr.mu.
func deviceAppUploadsLocked(test *ManagedTest) map[string]*DeviceAppUpload {
	uploads := map[string]*DeviceAppUpload{}
	for _, group := range test.Groups {
		if group.DeviceApp != nil {
			uploads[group.Name] = group.DeviceApp
		}
	}
	return uploads
}

// uploadDeviceApps sends the app files of the run's groups to their device
// clouds, once per account and file however many groups use it. A group that
// already has its reference in the script's account (its shakeout needed it,
// or another controller uploaded it before this one took over) is left
// alone. The caller holds the run's admission; ctx ends with the run, and an
// error fails its preparation.
func (tr *TestRunner) uploadDeviceApps(ctx context.Context, test *ManagedTest) error {
	jobs := tr.deviceAppJobs(test)
	if len(jobs) == 0 {
		return nil
	}
	uploaded := map[deviceAppKey]*DeviceAppUpload{}
	accountKey := tr.deviceAppAccountKey()
	for _, job := range jobs {
		upload, err := tr.uploadRunDeviceApp(ctx, job, accountKey, uploaded)
		if err != nil {
			return err
		}
		if upload == job.kept {
			continue
		}
		if err := tr.keepDeviceAppUpload(test, job, upload); err != nil {
			return fmt.Errorf("group %q: keep the uploaded app's reference: %w", job.group, err)
		}
		slog.Info("device app ready", "test", test.ID, "group", job.group, "provider", upload.Provider, "ref", upload.Ref)
	}
	return nil
}

// deviceAppJobs lists the run's groups that open an app file.
func (tr *TestRunner) deviceAppJobs(test *ManagedTest) []deviceAppJob {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	var jobs []deviceAppJob
	for index, group := range test.Groups {
		if _, has := deviceAppFile(group.script); !has {
			continue
		}
		project := strings.TrimSpace(group.script.ProjectID)
		if project == "" {
			project = test.ProjectID
		}
		job := deviceAppJob{index: index, group: group.Name, script: group.script, project: project,
			resolver: overlayRuntimeSecretResolver(cloneRuntimeSecretValues(group.runtimeSecretValues), tr.secretResolverForRunGroup(test, index, project))}
		if uploadedDeviceAppFits(group.script, group.DeviceApp) {
			kept := *group.DeviceApp
			job.kept = &kept
		}
		jobs = append(jobs, job)
	}
	return jobs
}

// uploadRunDeviceApp returns the upload a group's sessions open: job.kept
// when it is in the script's account, else what uploaded holds for the same
// file and account, else a new upload.
func (tr *TestRunner) uploadRunDeviceApp(ctx context.Context, job deviceAppJob, accountKey []byte, uploaded map[deviceAppKey]*DeviceAppUpload) (*DeviceAppUpload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request, err := resolveDeviceApp(job.script, job.project, job.resolver, accountKey)
	if err != nil {
		return nil, fmt.Errorf("group %q: %w", job.group, err)
	}
	if job.kept != nil && job.kept.Account == request.key.account {
		uploaded[request.key] = job.kept
		return job.kept, nil
	}
	if done := uploaded[request.key]; done != nil {
		return done, nil
	}
	ref, err := request.send(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("group %q: %w", job.group, err)
	}
	done := &DeviceAppUpload{Provider: request.key.provider, Ref: ref, SHA256: job.script.Config.Appium.App.File.SHA256, Account: request.key.account}
	uploaded[request.key] = done
	return done, nil
}

// keepDeviceAppUpload records the reference on the group and saves the run,
// so neither a later start of it nor another controller uploads again.
func (tr *TestRunner) keepDeviceAppUpload(test *ManagedTest, job deviceAppJob, upload *DeviceAppUpload) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if isTerminalTestStatus(test.Status) || job.index >= len(test.Groups) || test.Groups[job.index].Name != job.group {
		return fmt.Errorf("the run ended while its app was uploaded")
	}
	kept := *upload
	test.Groups[job.index].DeviceApp = &kept
	return tr.saveManagedTestRecord(test)
}

// deviceAppScriptError is an upload the script's own settings or file rule
// out, before anything is sent to the provider.
type deviceAppScriptError struct{ error }

func (e deviceAppScriptError) Unwrap() error { return e.error }

// resolveDeviceApp settles where one script's app file goes, with its
// secrets resolved.
func resolveDeviceApp(script *dsl.Script, project string, resolver engine.SecretResolver, accountKey []byte) (deviceAppRequest, error) {
	file, _ := deviceAppFile(script)
	config := engine.ProtocolConfig(script, resolver)
	request := deviceprovider.RequestFromConfig(config)
	name := protocol.ConfigString(config, "appium_provider")
	uploader, err := bindDeviceAppUploader(name, request, protocol.TargetPolicyHosts(config))
	if err != nil {
		return deviceAppRequest{}, deviceAppScriptError{fmt.Errorf("upload the app %s: %w", file.FileName, err)}
	}
	return deviceAppRequest{file: file, credential: keyedDeviceAppDigest(accountKey, "credential", request.ServerURL), uploader: uploader, key: deviceAppKey{
		provider: strings.ToLower(strings.TrimSpace(name)), account: deviceAppAccountDigest(accountKey, name, request.ServerURL),
		project: normalizeProjectID(project), sha256: file.SHA256,
	}}, nil
}

// open opens the file for the script's project only.
func (r deviceAppRequest) open() (io.ReadCloser, error) {
	source, err := fileasset.OpenProjectStorageRefLimited(r.file.StorageRef, r.key.project, fileasset.MaxAppBytes)
	if err != nil {
		slog.Warn("device app file unavailable", "project", r.key.project, "error", err)
	}
	return source, err
}

// send uploads the file and returns the provider's reference.
func (r deviceAppRequest) send(ctx context.Context) (ref string, err error) {
	defer func() {
		// The callers' goroutines serve other sessions and runs too.
		if recovered := recover(); recovered != nil {
			slog.Error("app upload panicked", "provider", r.key.provider, "panic", recovered)
			ref, err = "", fmt.Errorf("upload the app %s to %s: the upload failed unexpectedly", r.file.FileName, r.key.provider)
		}
	}()
	ref, err = r.uploader.UploadApp(ctx, deviceprovider.AppFile{Name: r.file.FileName, Size: r.file.SizeBytes, SHA256: r.file.SHA256, Open: r.open})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = errors.New("the upload took too long")
		}
		return "", fmt.Errorf("upload the app %s to %s: %w", r.file.FileName, r.key.provider, err)
	}
	return ref, nil
}

// deviceAppAccountDigest names a provider account: a keyed digest of the
// user name in the server URL, so a stored one gives no account away and
// matches none of another installation's. An access key can be renewed
// without the account changing, so it is left out.
func deviceAppAccountDigest(key []byte, provider, serverURL string) string {
	user := ""
	if parsed, err := url.Parse(strings.TrimSpace(serverURL)); err == nil {
		user = parsed.User.Username()
	}
	return keyedDeviceAppDigest(key, "account", strings.ToLower(strings.TrimSpace(provider))+"\x00"+user)
}

func keyedDeviceAppDigest(key []byte, purpose, text string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("apexload device app " + purpose + " v1\x00" + text))
	return hex.EncodeToString(mac.Sum(nil))
}

const deviceAppAccountKeySetting = "device_app_account_digest_key"

// deviceAppAccountKey is the installation's key for deviceAppAccountDigest.
// Without a store that can keep one (or while it cannot be read) the
// process's own is used, whose digests match no other process's: the worst
// case is one more upload.
func (tr *TestRunner) deviceAppAccountKey() []byte {
	if store, ok := tr.settingsStore.(interface {
		GetSetting(string) (string, error)
		settingsCompareAndSwapper
	}); ok {
		key, err := initializePersistentDigestKey(store.GetSetting, store.CompareAndSwapSetting, deviceAppAccountKeySetting, "device app account")
		if err == nil {
			return key
		}
		slog.Warn("the device app account key is unavailable", "error", err)
	}
	return tr.scriptShakeoutFingerprintKey[:]
}

// deviceAppNames is the app a config names, in config.appium.app and in its
// capabilities. An override may edit the capabilities map in place, so the
// names are taken before it is applied.
type deviceAppNames struct{ app, named deviceprovider.App }

func namedDeviceApp(config dsl.AppiumConfig) deviceAppNames {
	return deviceAppNames{
		app:   deviceprovider.App{Ref: strings.TrimSpace(config.App.Ref), ID: strings.TrimSpace(config.App.ID)},
		named: deviceprovider.CapabilityApp(config.Capabilities),
	}
}

// clearReplacedDeviceApp completes a partial override that names another app
// (fields over layer, laid over before): a reference replaces the file of
// the layers below and a file their reference, and the version and build
// they declared were about the app replaced, as they are when the override
// names another app id, or another app or id in appium.capabilities, whose
// app wins.
func clearReplacedDeviceApp(dst *dsl.AppiumConfig, before deviceAppNames, fields []string, layer dsl.AppiumAppConfig) {
	lists := func(path string) bool {
		return slices.ContainsFunc(fields, func(field string) bool {
			return field == path || strings.HasPrefix(field, path+".") || strings.HasPrefix(path, field+".")
		})
	}
	ref := lists("appium.app.ref") && strings.TrimSpace(layer.Ref) != ""
	file := lists("appium.app.file") && !layer.File.IsZero()
	id := lists("appium.app.id") && strings.TrimSpace(layer.ID) != "" && before.app.ID != "" && strings.TrimSpace(layer.ID) != before.app.ID
	named := deviceprovider.CapabilityApp(dst.Capabilities)
	capability := named.Ref != "" && named.Ref != before.named.Ref && named.Ref != before.app.Ref ||
		named.ID != "" && before.named.ID+before.app.ID != "" && named.ID != before.named.ID && named.ID != before.app.ID
	if ref && !file {
		dst.App.File = dsl.AppiumAppFile{}
	}
	if file && !ref {
		dst.App.Ref = ""
	}
	if ref == file && !id && !capability {
		return
	}
	if !lists("appium.app.version") {
		dst.App.Version = ""
	}
	if !lists("appium.app.build") {
		dst.App.Build = ""
	}
}
