package appium

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

const (
	// DefaultWDAPort is WebDriverAgent's own local port, which the first
	// session without a device list on an Appium host uses.
	DefaultWDAPort = 8100
	// FirstWDAPort and LastWDAPort are the local ports given to other
	// sessions. They end below the ports Appium's Android drivers take (from
	// 8200).
	FirstWDAPort = 8110
	LastWDAPort  = 8199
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
	const count = LastWDAPort - FirstWDAPort + 1
	for offset := range count {
		port := FirstWDAPort + (from-FirstWDAPort+offset)%count
		if p.used[host][port] == 0 {
			p.useLocked(host, port)
			return port
		}
	}
	return 0
}

// takeDefault gives out WebDriverAgent's own port, unless a session has it.
func (p *wdaPorts) takeDefault(host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used[host][DefaultWDAPort] > 0 {
		return false
	}
	p.useLocked(host, DefaultWDAPort)
	return true
}

// use notes the ports a script wrote itself, so no session is given one.
func (p *wdaPorts) use(host string, ports []int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, port := range ports {
		p.useLocked(host, port)
	}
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

func (p *wdaPorts) free(host string, ports []int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, port := range ports {
		if p.used[host][port]--; p.used[host][port] <= 0 {
			delete(p.used[host], port)
		}
	}
	if len(p.used[host]) == 0 {
		delete(p.used, host)
	}
}

// wdaPort is what a virtual user holds, for all the sessions it opens: its
// port or, of a list whose script writes the first port, the whole list's, so
// no other session gets a port that an entry has yet to use. The zero value
// holds none. chosen is the port the script leaves to APEX, the driver's
// default included, which may change; 0 for one the script writes.
type wdaPort struct {
	host   string
	ports  []int
	chosen int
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

// takeWDAPort gives an iOS session its own WebDriverAgent port, unless the
// script runs WebDriverAgent itself: the port it answers on is only noted, when
// that is on the Appium host. The first session without a device list
// keeps WebDriverAgent's default, which is only noted here. Any other gets one
// from the range: entry 1 of a list asks for the first port, entry 2 for the
// second, so a device usually gets the port of its last run back, where its
// WebDriverAgent may still answer. A port the script writes is used as it is;
// beside a list it is the first entry's (deviceprovider.WrittenWDAPorts).
// With the range full the session is sent no port: no Mac has that many
// iPads, so the host is a hub, and each Mac behind it has its own ports.
func (a *Appium) takeWDAPort() error {
	a.freeWDAPort()
	if !a.ownIOS {
		return nil
	}
	host := appiumHost(a.driver.base)
	if urls := deviceprovider.WebDriverAgentURLs(a.capabilities); len(urls) > 0 {
		if ports := ownWDAPorts(host, urls); len(ports) > 0 {
			a.wdaPort = wdaPort{host: host, ports: ports}
			openWDAPorts.use(host, ports)
		}
		return nil
	}
	if deviceprovider.CapabilityWritten(a.capabilities, deviceprovider.WDALocalPort) {
		capabilities, ports, err := deviceprovider.WrittenWDAPorts(a.capabilities, a.device)
		if err != nil {
			return err
		}
		a.capabilities, a.wdaPort = capabilities, wdaPort{host: host, ports: ports}
		openWDAPorts.use(host, ports)
		return nil
	}
	if a.device.Index == 0 && openWDAPorts.takeDefault(host) {
		a.wdaPort = wdaPort{host: host, ports: []int{DefaultWDAPort}, chosen: DefaultWDAPort}
		return nil
	}
	a.chooseWDAPort(host, FirstWDAPort+max(a.device.Index, 1)-1)
	return nil
}

// ownWDAPorts are the ports of the Appium host on which a WebDriverAgent that
// the script runs itself answers: a loopback address there is the Appium
// host's own. An iPad's address on the network takes none.
func ownWDAPorts(host string, urls []string) []int {
	var ports []int
	for _, text := range urls {
		address, err := url.Parse(text)
		if err != nil {
			continue
		}
		if at := appiumHost(address); at != host && at != "localhost" {
			continue
		}
		if port, err := strconv.Atoi(address.Port()); err == nil && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	return ports
}

// chooseWDAPort gives the session a free port of the range; false when there
// is none.
func (a *Appium) chooseWDAPort(host string, from int) bool {
	port := openWDAPorts.take(host, from)
	if port == 0 {
		return false
	}
	a.wdaPort = wdaPort{host: host, ports: []int{port}, chosen: port}
	// A copy: a session request that was given up on may still read the map.
	a.capabilities = maps.Clone(a.capabilities)
	a.capabilities["appium:"+deviceprovider.WDALocalPort] = port
	return true
}

// moveWDAPort takes another port when the server says that the chosen one, or
// the default, is in use on its host, which APEX cannot see. moved is false for
// any other error, and for a port the script writes.
func (a *Appium) moveWDAPort(cause error) (moved bool) {
	if a.wdaPort.chosen == 0 || !portInUse(cause, a.wdaPort.chosen) {
		return false
	}
	held := a.wdaPort
	if !a.chooseWDAPort(held.host, max(held.chosen+1, FirstWDAPort)) {
		return false
	}
	openWDAPorts.free(held.host, held.ports)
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

// freeWDAPort gives the ports back once no session of the virtual user can
// still use it: a request given up on may yet open one.
func (a *Appium) freeWDAPort() {
	held := a.wdaPort
	a.wdaPort = wdaPort{}
	if len(held.ports) == 0 {
		return
	}
	pending := a.lateSessions
	if len(pending) == 0 {
		openWDAPorts.free(held.host, held.ports)
		return
	}
	go func() {
		for _, done := range pending {
			<-done
		}
		openWDAPorts.free(held.host, held.ports)
	}()
}
