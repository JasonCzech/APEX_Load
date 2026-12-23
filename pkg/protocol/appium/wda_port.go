package appium

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

const (
	wdaLocalPortCapability = "wdaLocalPort"
	// firstWDAPort and lastWDAPort are the local ports given to
	// WebDriverAgent. They leave out its default 8100, which a session
	// without a device list uses, and end below the ports Appium's Android
	// drivers take (from 8200).
	firstWDAPort = 8110
	lastWDAPort  = 8199
	// maxWDAPortTries is how many ports one session is asked for with when
	// the Appium host has other programs on them.
	maxWDAPortTries = 3
)

// wdaPorts are the WebDriverAgent ports this process has in use, by Appium
// host. Two iPads on one Mac need two local ports, and only this process
// knows all the sessions it opens there: the driver would take the other
// session's port for a leftover of its own.
type wdaPorts struct {
	mu   sync.Mutex
	used map[string]map[int]int
}

var openWDAPorts wdaPorts

// take gives out the first free port of the host from port from on, going
// round once; 0 when all are taken.
func (p *wdaPorts) take(host string, from int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	const count = lastWDAPort - firstWDAPort + 1
	for offset := range count {
		port := firstWDAPort + (from-firstWDAPort+offset)%count
		if p.used[host][port] == 0 {
			p.useLocked(host, port)
			return port
		}
	}
	return 0
}

// use notes a port a script wrote itself, so no session is given it.
func (p *wdaPorts) use(host string, port int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.useLocked(host, port)
}

func (p *wdaPorts) useLocked(host string, port int) {
	if p.used == nil {
		p.used = map[string]map[int]int{}
	}
	if p.used[host] == nil {
		p.used[host] = map[int]int{}
	}
	p.used[host][port]++
}

func (p *wdaPorts) free(host string, port int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used[host][port]--; p.used[host][port] <= 0 {
		delete(p.used[host], port)
	}
	if len(p.used[host]) == 0 {
		delete(p.used, host)
	}
}

// wdaPort is the port a virtual user holds, for all the sessions it opens;
// the zero value holds none. chosen: APEX chose it, so it may change.
type wdaPort struct {
	host   string
	port   int
	chosen bool
}

// appiumHost names the machine of an Appium server: two servers on one Mac
// share its ports.
func appiumHost(server *url.URL) string {
	host := strings.ToLower(server.Hostname())
	if ip := net.ParseIP(host); host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && ip.IsLoopback() {
		return "localhost"
	}
	return host
}

// takeWDAPort gives a session of an iOS device list its own WebDriverAgent
// port, unless the script writes one or runs WebDriverAgent itself. Entry 1
// asks for the first port, entry 2 for the second, so a device usually gets
// the port of its last run back, where its WebDriverAgent may still answer.
func (a *Appium) takeWDAPort() error {
	a.freeWDAPort()
	if !a.ownIOS || deviceprovider.CapabilityWritten(a.capabilities, "webDriverAgentUrl") {
		return nil
	}
	host := appiumHost(a.driver.base)
	if deviceprovider.CapabilityWritten(a.capabilities, wdaLocalPortCapability) {
		if port, ok := deviceprovider.CapabilityNumber(a.capabilities, wdaLocalPortCapability); ok && port >= 1 {
			openWDAPorts.use(host, int(port))
			a.wdaPort = wdaPort{host: host, port: int(port)}
		}
		return nil
	}
	if a.device.Index == 0 {
		return nil
	}
	return a.chooseWDAPort(host, firstWDAPort+a.device.Index-1)
}

func (a *Appium) chooseWDAPort(host string, from int) error {
	port := openWDAPorts.take(host, from)
	if port == 0 {
		return fmt.Errorf("this generator already uses all the WebDriverAgent ports from %d to %d on the Appium host: run fewer iOS sessions there", firstWDAPort, lastWDAPort)
	}
	a.wdaPort = wdaPort{host: host, port: port, chosen: true}
	// A copy: a session request that was given up on may still read the map.
	a.capabilities = maps.Clone(a.capabilities)
	a.capabilities["appium:"+wdaLocalPortCapability] = port
	return nil
}

// moveWDAPort takes another port when the server says that the chosen one is
// in use on its host, which APEX cannot see. moved is false for any other
// error.
func (a *Appium) moveWDAPort(cause error) (moved bool) {
	if !a.wdaPort.chosen || !portInUse(cause, a.wdaPort.port) {
		return false
	}
	held := a.wdaPort
	if a.chooseWDAPort(held.host, held.port+1) != nil {
		return false
	}
	openWDAPorts.free(held.host, held.port)
	return true
}

func portInUse(err error, port int) bool {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return false
	}
	message := strings.ToLower(failure.message)
	return strings.Contains(message, fmt.Sprint(port)) &&
		(strings.Contains(message, "is occupied") || strings.Contains(message, "eaddrinuse") || strings.Contains(message, "already in use"))
}

// freeWDAPort gives the port back once no session of the virtual user can
// still use it: a request given up on may yet open one.
func (a *Appium) freeWDAPort() {
	held := a.wdaPort
	a.wdaPort = wdaPort{}
	if held.port == 0 {
		return
	}
	pending := a.lateSessions
	if len(pending) == 0 {
		openWDAPorts.free(held.host, held.port)
		return
	}
	go func() {
		for _, done := range pending {
			<-done
		}
		openWDAPorts.free(held.host, held.port)
	}()
}
