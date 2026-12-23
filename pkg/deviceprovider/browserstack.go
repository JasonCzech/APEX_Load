package deviceprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// BrowserStack App Automate's documented hosts.
const browserStackAPI = "https://api-cloud.browserstack.com"

var browserStackHubs = []string{"hub-cloud.browserstack.com", "hub.browserstack.com"}

// browserStackOptionsKey is the vendor capability that holds the options.
const browserStackOptionsKey = "bstack:options"

// maxBrowserStackIdleSeconds is the documented idleTimeout maximum; the
// default is 90 seconds.
const maxBrowserStackIdleSeconds = 300

var browserStackOptions = map[string]optionSpec{
	"device":               {kind: optionText},
	"os_version":           {kind: optionText},
	"project":              {kind: optionText},
	"build":                {kind: optionText},
	"name":                 {kind: optionText},
	"video":                {kind: optionSwitch},
	"device_logs":          {kind: optionSwitch},
	"network_logs":         {kind: optionSwitch},
	"idle_timeout_seconds": {kind: optionSeconds, maximum: maxBrowserStackIdleSeconds},
}

// browserStackAppRef is an uploaded app's reference or its custom id.
var browserStackAppRef = regexp.MustCompile(`^(bs://[A-Za-z0-9]+|[A-Za-z0-9._-]{1,100})$`)

// browserStack opens sessions on BrowserStack App Automate.
type browserStack struct{}

func (browserStack) Name() string { return BrowserStack }

func (browserStack) ValidateOptions(options map[string]any) error {
	return checkOptions(BrowserStack, options, browserStackOptions)
}

// Plan writes the options into bstack:options, in the shape of the one full
// W3C example the documentation gives; the script's own bstack:options keys
// win over them one by one. A switch is sent as the documentation's samples
// send it: text for video and deviceLogs, a boolean for networkLogs.
func (p browserStack) Plan(request SessionRequest) (SessionPlan, error) {
	if err := p.ValidateOptions(request.Options); err != nil {
		return SessionPlan{}, err
	}
	request, err := request.onDevice(BrowserStack)
	if err != nil {
		return SessionPlan{}, err
	}
	if err := checkHub(BrowserStack, request.ServerURL, browserStackHubs); err != nil {
		return SessionPlan{}, err
	}
	for key := range request.Capabilities {
		if strings.HasPrefix(key, "browserstack.") {
			return SessionPlan{}, fmt.Errorf("capability %s is BrowserStack's legacy form, which it does not accept beside bstack:options: write it inside bstack:options", key)
		}
	}
	if err := checkAppRef(BrowserStack, request.App.Ref, browserStackAppRef, "bs://<id>, as the upload answered it, or the app's custom id"); err != nil {
		return SessionPlan{}, err
	}
	capabilities := MergeCapabilities(planApp(request), request.Capabilities)
	var own map[string]any
	if written, present := capabilities[browserStackOptionsKey]; present {
		var isMap bool
		if own, isMap = written.(map[string]any); !isMap {
			return SessionPlan{}, errors.New("capability bstack:options must be an object")
		}
	}
	vendor := map[string]any{}
	for option, names := range map[string][]string{
		// The first name is sent; the script may have written any of them,
		// in bstack:options or, as some pages show, beside it.
		"device":     {"deviceName", "device"},
		"os_version": {"osVersion", "os_version", "platformVersion"},
		"project":    {"projectName", "project"},
		"build":      {"buildName", "build"},
		"name":       {"sessionName", "name"},
	} {
		text := optionString(request.Options, option)
		if text == "" {
			continue
		}
		if _, written := writtenCapability(own, names...); written {
			continue
		}
		if _, written := writtenCapability(capabilities, names...); written {
			continue
		}
		vendor[names[0]] = text
	}
	if on, ok := switchValue(request.Options["video"]); ok {
		vendor["video"] = strconv.FormatBool(on)
	} else if request.Video {
		vendor["video"] = "true"
	}
	if on, ok := switchValue(request.Options["device_logs"]); ok {
		vendor["deviceLogs"] = strconv.FormatBool(on)
	}
	if on, ok := switchValue(request.Options["network_logs"]); ok {
		vendor["networkLogs"] = on
	}
	if seconds, ok := wholeNumber(request.Options["idle_timeout_seconds"]); ok {
		vendor["idleTimeout"] = seconds
	}
	vendor = MergeCapabilities(vendor, own)
	if on, ok := switchValue(vendor["video"]); request.Video && ok && !on {
		return SessionPlan{}, errors.New("browserstack is told not to record the session (option video or bstack:options.video is false), but config.appium.evidence.video keeps its recording: change one of them")
	}
	if len(vendor) > 0 {
		capabilities[browserStackOptionsKey] = vendor
	}
	return SessionPlan{ServerURL: request.ServerURL, Capabilities: capabilities}, nil
}

// Describe names the session by its WebDriver session id, which is the id
// BrowserStack's API knows it by.
func (browserStack) Describe(session string, returned map[string]any) SessionRecord {
	record := DescribeDevice(returned)
	record.Provider = BrowserStack
	record.ProviderRef = sessionID(session)
	return record
}

func (browserStack) Bind(request SessionRequest, policyHosts []string) (Provider, error) {
	client, err := newEvidenceClient(browserStackAPI, request.ServerURL, policyHosts)
	if err != nil {
		return nil, err
	}
	return browserStackSessions{client: client}, nil
}

// browserStackSessions is browserStack bound to a run's account.
type browserStackSessions struct {
	browserStack
	client *evidenceClient
}

// browserStackSession is the part of GET sessions/{id}.json the adapter
// reads. public_url is left alone: it opens the session to anyone.
type browserStackSession struct {
	Session struct {
		Status     string `json:"status"`
		Device     string `json:"device"`
		OSVersion  string `json:"os_version"`
		BrowserURL string `json:"browser_url"`
		VideoURL   string `json:"video_url"`
		AppDetails struct {
			AppVersion string `json:"app_version"`
		} `json:"app_details"`
	} `json:"automation_session"`
}

func (p browserStackSessions) session(ctx context.Context, record SessionRecord) (browserStackSession, error) {
	var answer browserStackSession
	if record.ProviderRef == "" {
		return answer, errors.New("browserstack did not name the session")
	}
	err := p.client.getJSON(ctx, "/app-automate/sessions/"+url.PathEscape(record.ProviderRef)+".json", &answer)
	return answer, err
}

// NamesAppVersions: app_details has the version once BrowserStack has read
// the app, which can be after it lists the session.
func (browserStackSessions) NamesAppVersions() {}

// CompleteRecord adds the session's dashboard link and the version of the
// app BrowserStack opened, and the device model and OS version where the
// session's own answer named none.
func (p browserStackSessions) CompleteRecord(ctx context.Context, record SessionRecord) (SessionRecord, error) {
	answer, err := p.session(ctx, record)
	if err != nil {
		return record, err
	}
	record.DashboardURL = providerDashboardURL(answer.Session.BrowserURL, "browserstack.com")
	record = record.WithAppBuild(AppSourceProvider, answer.Session.AppDetails.AppVersion, "")
	return record.fillDevice(answer.Session.Device, answer.Session.OSVersion), nil
}

// SessionVideo downloads the session's recording once BrowserStack lists
// it for an ended session.
func (p browserStackSessions) SessionVideo(ctx context.Context, record SessionRecord, w io.Writer, limit int64) (int64, error) {
	answer, err := p.session(ctx, record)
	if err != nil {
		return 0, err
	}
	if strings.EqualFold(answer.Session.Status, "running") || strings.TrimSpace(answer.Session.VideoURL) == "" {
		return 0, ErrArtifactNotReady
	}
	return p.client.download(ctx, answer.Session.VideoURL, w, limit)
}

// UploadApp sends the file to BrowserStack's app storage, which keeps it 30
// days.
func (p browserStackSessions) UploadApp(ctx context.Context, file AppFile) (string, error) {
	var answer struct {
		AppURL string `json:"app_url"`
	}
	if err := p.client.uploadMultipart(ctx, p.client.api.JoinPath("/app-automate/upload"), file, &answer); err != nil {
		return "", err
	}
	if !strings.HasPrefix(answer.AppURL, "bs://") || !browserStackAppRef.MatchString(answer.AppURL) {
		return "", errors.New("the upload was accepted, but its answer names no bs:// app")
	}
	return answer.AppURL, nil
}
