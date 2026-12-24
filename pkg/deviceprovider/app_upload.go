package deviceprovider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// appUploadTimeout bounds one app file on its way to the provider.
	appUploadTimeout = 20 * time.Minute
	// maxProviderErrorBytes bounds how much of a refusal is read.
	maxProviderErrorBytes = 64 << 10
	// maxProviderErrorRunes bounds the provider's own words in an error.
	maxProviderErrorRunes = 200
)

// postJSON sends one API call with a JSON body and reads its answer.
func (c *evidenceClient) postJSON(ctx context.Context, target *url.URL, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, apiCallTimeout)
	defer cancel()
	response, err := c.write(ctx, http.MethodPost, target, http.Header{"Content-Type": {"application/json"}}, bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return readUploadAnswer(response.Body, out)
}

// uploadMultipart sends the file as the form field "file" and reads the
// API's answer.
func (c *evidenceClient) uploadMultipart(ctx context.Context, target *url.URL, file AppFile, out any) error {
	var frame bytes.Buffer
	form := multipart.NewWriter(&frame)
	if _, err := form.CreateFormFile("file", file.Name); err != nil {
		return err
	}
	head := frame.Len()
	if err := form.Close(); err != nil {
		return err
	}
	framing := frame.Bytes()
	response, err := c.sendFile(ctx, http.MethodPost, target, http.Header{"Content-Type": {form.FormDataContentType()}}, file, framing[:head], framing[head:])
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return readUploadAnswer(response.Body, out)
}

// putFile writes the file to a pre-signed link, which gets no credentials.
func (c *evidenceClient) putFile(ctx context.Context, raw string, header http.Header, file AppFile) error {
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return errors.New("the device provider gave an invalid upload link")
	}
	header.Set("Content-Type", "application/octet-stream")
	response, err := c.sendFile(ctx, http.MethodPut, target, header, file, nil, nil)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

// sendFile streams the file between head and tail, checking it against the
// size and SHA-256 the script recorded as it goes.
func (c *evidenceClient) sendFile(ctx context.Context, method string, target *url.URL, header http.Header, file AppFile, head, tail []byte) (*http.Response, error) {
	if err := checkAppFile(file); err != nil {
		return nil, err
	}
	source, err := file.Open()
	if err != nil {
		return nil, AppFileError("the stored app file could not be opened: select the file again")
	}
	defer source.Close()
	ctx, cancel := context.WithTimeout(ctx, appUploadTimeout)
	content := newVerifiedFile(source, file)
	length := int64(len(head)+len(tail)) + file.Size
	body := &uploadBody{source: io.MultiReader(bytes.NewReader(head), content, bytes.NewReader(tail)), left: length}
	response, err := c.write(ctx, method, target, header, body, length)
	// The provider can answer while the transport still reads the file.
	sent := body.stop()
	if content.err != nil {
		// The file, not the provider, stopped the upload.
		err = content.err
	} else if err == nil && !sent {
		err = fmt.Errorf("%s answered before it had the whole file", target.Hostname())
	}
	if err != nil {
		if response != nil {
			response.Body.Close()
		}
		cancel()
		return nil, err
	}
	response.Body = &cancelOnClose{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

// uploadBody is a request body that can be stopped: net/http may go on
// reading a body after it returned the answer.
type uploadBody struct {
	mu      sync.Mutex
	source  io.Reader
	left    int64
	stopped bool
}

func (b *uploadBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return 0, http.ErrBodyReadAfterClose
	}
	n, err := b.source.Read(p)
	b.left -= int64(n)
	return n, err
}

// stop ends the reads and reports whether the whole body was read. The
// source is no longer used once it returns.
func (b *uploadBody) stop() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	return b.left == 0
}

// cancelOnClose ends a request's context when its answer has been read.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	defer c.cancel()
	return c.ReadCloser.Close()
}

// write sends a request that changes something at the provider. It goes
// only where a read may (checkURL), follows no redirect, and carries the
// credentials only to the API host. An answer other than 2xx is an error
// with the provider's own message, without credentials or links.
func (c *evidenceClient) write(ctx context.Context, method string, target *url.URL, header http.Header, body io.Reader, length int64) (*http.Response, error) {
	if err := c.checkURL(target); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), io.NopCloser(body))
	if err != nil {
		return nil, errors.New("the device provider gave an invalid upload link")
	}
	req.Header, req.ContentLength = header, length
	if c.isAPI(target) {
		req.SetBasicAuth(c.username, c.password)
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		// url.Error prints the URL.
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return nil, fmt.Errorf("%s did not take the upload: %w", target.Hostname(), err)
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	defer response.Body.Close()
	message := fmt.Sprintf("%s answered HTTP %d", target.Hostname(), response.StatusCode)
	if said := c.providerMessage(response.Body); said != "" {
		message += ": " + said
	}
	return nil, errors.New(message)
}

var linkInMessage = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)

// providerMessage is what a refusal says, from the JSON fields the
// providers use; a page or XML is left out. Credentials and links are
// removed: the message goes into the run's log and failure reason.
func (c *evidenceClient) providerMessage(body io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(body, maxProviderErrorBytes))
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	var said string
	for _, key := range []string{"error", "message", "detail"} {
		if text, _ := fields[key].(string); strings.TrimSpace(text) != "" {
			said = text
			break
		}
	}
	said = linkInMessage.ReplaceAllString(said, "(link removed)")
	for _, secret := range []string{base64.StdEncoding.EncodeToString([]byte(c.username + ":" + c.password)), c.password, url.QueryEscape(c.password), url.PathEscape(c.password), c.username} {
		if secret != "" {
			said = strings.ReplaceAll(said, secret, "***")
		}
	}
	return cleanFieldTo(said, maxProviderErrorRunes)
}

// readUploadAnswer reads an accepted call's JSON. Unlike a read, a broken
// answer is not asked for again: the call may have been carried out.
func readUploadAnswer(source io.Reader, out any) error {
	if err := decodeAnswer(source, out); err != nil {
		if errors.Is(err, ErrArtifactNotReady) {
			return errors.New("the device provider's answer to the upload broke off")
		}
		return err
	}
	return nil
}
