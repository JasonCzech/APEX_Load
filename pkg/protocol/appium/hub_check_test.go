package appium

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckHub(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []int
		asked   int32
		want    string
	}{
		{name: "ready", answers: []int{200}, asked: 1},
		{name: "a hub that wants credentials", answers: []int{401}, asked: 1},
		{name: "a hub without the route", answers: []int{404}, asked: 1},
		{name: "a redirect is an answer", answers: []int{302}, asked: 1},
		{name: "one bad answer", answers: []int{503, 200}, asked: 2},
		{name: "down", answers: []int{503, 502, 200}, asked: 2, want: "answered HTTP 502"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := asked.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/wd/hub/status" || r.Header.Get("Authorization") != "" {
					t.Errorf("asked %s %s with credentials %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
				}
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.answers[min(int(n), len(tc.answers))-1])
			}))
			defer server.Close()
			err := CheckHub(context.Background(), strings.Replace(server.URL, "://", "://user:key@", 1)+"/wd/hub/", nil)
			if asked.Load() != tc.asked {
				t.Errorf("asked %d times, want %d", asked.Load(), tc.asked)
			}
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			host := strings.TrimPrefix(server.URL, "http://")
			if err == nil || err.Error() != "the appium server "+host+" "+tc.want {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestCheckHubNamesOnlyTheHostOfAServerThatIsNotThere(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	host := strings.TrimPrefix(closed.URL, "http://")
	closed.Close()
	err := CheckHub(context.Background(), "http://user:key@"+host+"/wd/hub?token=abc", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "the appium server "+host+" cannot be reached: ") || strings.Contains(err.Error(), "key") || strings.Contains(err.Error(), "abc") {
		t.Fatalf("err = %v", err)
	}
	if err := CheckHub(context.Background(), "ftp://user:key@"+host, nil); err == nil || strings.Contains(err.Error(), "key") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckHubEndsWithItsContext(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := CheckHub(ctx, server.URL, nil); err == nil || !strings.Contains(err.Error(), "no answer in time") {
		t.Fatalf("err = %v", err)
	}
	stopped, stop := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, stop)
	if err := CheckHub(stopped, server.URL, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("took %s", took)
	}
}

// A governed run's check goes through the environment's proxy only when the
// run's target policy allows that proxy, as its sessions do.
func TestCheckHubHoldsTheProxyToTheTargetPolicy(t *testing.T) {
	const hub = "http://hub.example/wd/hub"
	if os.Getenv("APEXLOAD_HUB_CHECK_SUBPROC") == "1" {
		for _, tc := range []struct {
			hosts []string
			want  string
		}{
			{nil, ""},
			{[]string{"hub.example", "127.0.0.1"}, ""},
			{[]string{"hub.example"}, "the environment's proxy is not valid, or the run's target policy does not allow it"},
			{[]string{"127.0.0.1"}, `outbound target host "hub.example" is not allowed`},
		} {
			err := CheckHub(context.Background(), hub, tc.hosts)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "proxy-key")) {
				t.Errorf("policy %v: %v, want %q", tc.hosts, err, tc.want)
			}
		}
		return
	}
	var asked atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.String() == hub+"/status" {
			asked.Add(1)
		}
	}))
	defer proxy.Close()
	proxyURL := strings.Replace(proxy.URL, "://", "://user:proxy-key@", 1)
	// net/http reads the environment's proxy once per process.
	cmd := exec.Command(os.Args[0], "-test.run=^TestCheckHubHoldsTheProxyToTheTargetPolicy$")
	cmd.Env = append(os.Environ(), "APEXLOAD_HUB_CHECK_SUBPROC=1", "HTTP_PROXY="+proxyURL, "http_proxy="+proxyURL, "NO_PROXY=", "no_proxy=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := asked.Load(); got != 2 {
		t.Fatalf("the proxy was asked %d times, want 2", got)
	}
}
