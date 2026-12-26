package deviceprovider

import (
	"slices"
	"strings"
	"sync"
)

// OpenDevices knows which device each virtual user of one group runs on in
// this process, by the udid its session reported. A plain Appium server can
// open one phone for two entries, and the run would measure it as two. It
// also knows the udids that no error of the group may repeat. The nil value
// knows nothing and refuses nothing.
type OpenDevices struct {
	mu     sync.Mutex
	held   map[int]heldDevice
	hidden []string
	// names and serials are what the devices' owners call them and their
	// serial numbers, which no error of the group may repeat either.
	names, serials []string
}

type heldDevice struct {
	udid string
	// lost: the session on the device ended, and its virtual user has not
	// opened another yet.
	lost bool
}

// Claim takes the device for the virtual user at a list position, in place
// of the one it had. When another one holds it, that one's position is
// returned and nothing changes, unless both have lost their session: a grid
// that restarts can give each the other's device, so then the two trade.
// The other one keeps the traded device until it claims what it opens next.
// A blank udid names no device to take, nor one to trade.
func (o *OpenDevices) Claim(index int, udid string) (holder int, ok bool) {
	if o == nil {
		return 0, true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if udid != "" {
		for other, held := range o.held {
			if other == index || held.udid != udid {
				continue
			}
			own := o.held[index]
			if !held.lost || !own.lost || own.udid == "" {
				return other, false
			}
			o.held[other] = own
			break
		}
	}
	if o.held == nil {
		o.held = map[int]heldDevice{}
	}
	o.held[index] = heldDevice{udid: udid}
	return 0, true
}

// Lose notes that the virtual user's session ended. It keeps its device, for
// the session that replaces the lost one.
func (o *OpenDevices) Lose(index int) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if held, ok := o.held[index]; ok {
		held.lost = true
		o.held[index] = held
	}
}

// Release gives the virtual user's device back.
func (o *OpenDevices) Release(index int) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.held, index)
}

// Hide keeps these udids out of the errors of every virtual user of the
// group, for as long as the group runs.
func (o *OpenDevices) Hide(udids ...string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, udid := range udids {
		if udid = strings.TrimSpace(udid); udid != "" && !slices.Contains(o.hidden, udid) {
			o.hidden = append(o.hidden, udid)
		}
	}
}

// HideNames keeps what devices are called out of the errors of every virtual
// user of the group.
func (o *OpenDevices) HideNames(names ...string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.names = addHidden(o.names, names)
}

// HideSerials does the same for serial numbers.
func (o *OpenDevices) HideSerials(serials ...string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.serials = addHidden(o.serials, serials)
}

// OwnedIn is the hidden names and serial numbers that the text holds, however
// they are cased.
func (o *OpenDevices) OwnedIn(text string) (names, serials []string) {
	if o == nil {
		return nil, nil
	}
	text = strings.ToLower(text)
	o.mu.Lock()
	defer o.mu.Unlock()
	absent := func(hidden string) bool { return !strings.Contains(text, strings.ToLower(hidden)) }
	return slices.DeleteFunc(slices.Clone(o.names), absent), slices.DeleteFunc(slices.Clone(o.serials), absent)
}

func addHidden(hidden, more []string) []string {
	for _, text := range more {
		if text = strings.TrimSpace(text); text != "" && !slices.Contains(hidden, text) {
			hidden = append(hidden, text)
		}
	}
	return hidden
}

// HiddenIn is the hidden udids that the text holds, however they are cased.
func (o *OpenDevices) HiddenIn(text string) []string {
	if o == nil {
		return nil
	}
	text = strings.ToLower(text)
	o.mu.Lock()
	defer o.mu.Unlock()
	var found []string
	for _, udid := range o.hidden {
		if strings.Contains(text, strings.ToLower(udid)) {
			found = append(found, udid)
		}
	}
	return found
}
