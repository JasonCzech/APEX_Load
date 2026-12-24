package engine

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// DeviceHubPreflightTimeout bounds asking the Appium servers of a run's
// device groups whether they answer.
const DeviceHubPreflightTimeout = 10 * time.Second

// PreflightDeviceHubs checks the Appium server of every device group on this
// generator before the run: a local run while it initializes, a distributed
// one when its assignment is staged. Once they answered, later calls ask no
// more; a failed check is not remembered, so its caller may try again.
func (mge *MultiGroupEngine) PreflightDeviceHubs(ctx context.Context) error {
	if mge == nil {
		return fmt.Errorf("multi-group engine is unavailable")
	}
	mge.mu.Lock()
	answered := mge.deviceHubsAnswered
	groups := append([]GroupConfig(nil), mge.groups...)
	mge.mu.Unlock()
	if answered {
		return nil
	}
	if err := CheckDeviceHubs(ctx, groups); err != nil {
		return err
	}
	mge.mu.Lock()
	mge.deviceHubsAnswered = true
	mge.mu.Unlock()
	return nil
}

// CheckDeviceHubs asks each distinct Appium server of the groups that have a
// device list whether it answers, once, side by side. No session is opened:
// a server that is down would otherwise fail every device one by one, after
// the run started. The error names the first such group and the server's
// host, never its credentials.
func CheckDeviceHubs(ctx context.Context, groups []GroupConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	type hub struct {
		group  GroupConfig
		answer chan error
	}
	var hubs []hub
	asked := map[string]bool{}
	checkCtx, cancel := context.WithTimeout(ctx, DeviceHubPreflightTimeout)
	defer cancel()
	for _, group := range groups {
		if group.VUsers <= 0 || !hasDeviceList(group.Script) {
			continue
		}
		config := buildGroupProtoConfig(group, "load")
		serverURL := deviceSessionServerURL(config)
		policy := protocol.TargetPolicyHosts(config)
		key := deviceHubKey(serverURL, policy)
		if asked[key] {
			continue
		}
		asked[key] = true
		answer := make(chan error, 1)
		hubs = append(hubs, hub{group: group, answer: answer})
		go func() {
			answer <- appiumprotocol.CheckHub(checkCtx, serverURL, policy)
		}()
	}
	for _, hub := range hubs {
		if err := <-hub.answer; err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("group %q device hub check: %s", hub.group.Name, scrubSensitiveTextWithConfig(err.Error(), hub.group.RedactionConfig))
		}
	}
	return nil
}

// deviceHubKey is the same for the groups whose check asks the same server
// under the same policy, whatever account they use there.
func deviceHubKey(serverURL string, policy []string) string {
	if parsed, err := url.Parse(serverURL); err == nil {
		parsed.User = nil
		serverURL = strings.TrimRight(parsed.String(), "/")
	}
	return serverURL + "\n" + strings.Join(policy, ",")
}

// deviceSessionServerURL is the Appium server a group's sessions open on:
// its session plan's, or the script's when the plan cannot be made (each
// session then says why).
func deviceSessionServerURL(config map[string]any) string {
	if provider, err := deviceprovider.Lookup(protocol.ConfigString(config, "appium_provider")); err == nil {
		if plan, err := provider.Plan(deviceprovider.RequestFromConfig(config)); err == nil {
			return plan.ServerURL
		}
	}
	return protocol.ConfigString(config, "appium_server_url")
}
