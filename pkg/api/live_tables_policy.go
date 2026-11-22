package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Persisting live output is a reusable data-pool write, including when it is
// performed automatically after a run. Keep both finalization paths aligned.
const liveTablePersistenceServiceAccountScope = "scripts:write"

// Continuation requires every live table to survive the controller process.
// Recovery restores all tables before generator ownership rotates; memory-only
// bindings retain the existing fail-on-controller-loss behavior.
var errLiveTableHAContinuationUnavailable = errors.New("live controller continuation requires durable tables; choose durable mode or fail-on-controller-loss")

func validateLiveTableContinuation(bindings []storage.ScenarioDataPoolBinding, assignment *GeneratorAssignmentSettings) error {
	if effectiveFailoverPolicy(assignment) == failoverPolicyContinue {
		for _, binding := range bindings {
			if binding.AccessMode == "live" && binding.Scope != "project" && (binding.LiveOptions == nil || !strings.EqualFold(strings.TrimSpace(binding.LiveOptions.Durability), "durable")) {
				return errLiveTableHAContinuationUnavailable
			}
		}
	}
	return nil
}

func (tr *TestRunner) validateLiveTablePolicy(projectID string) error {
	if tr.projectStore == nil {
		return errors.New("live table project policy is unavailable")
	}
	project, err := tr.projectStore.GetProject(projectID)
	if err != nil || project == nil {
		return errors.New("live table project is unavailable")
	}
	policies, ok := tr.dataPoolStore.(storage.DomainFeaturePolicyStore)
	if !ok {
		return errors.New("live table domain policy is unavailable")
	}
	policy, err := policies.GetDomainFeaturePolicy(project.DomainID)
	if err != nil {
		return errors.New("live table domain policy is unavailable")
	}
	for _, state := range domainFeatureResponse(policy).Features {
		if state.ID == "data.live_tables" {
			if !state.EffectiveEnabled {
				return errors.New("live tables are disabled for this domain")
			}
			return nil
		}
	}
	return errors.New("live table domain policy is unavailable")
}

// Finalization is a separate pool mutation. Re-read the initiating principal's
// current grants; possession of an earlier run-start authorization is not a
// perpetual permission to change a reusable data pool.
func (tr *TestRunner) authorizeLiveTablePersistence(test *ManagedTest) error {
	tr.mu.RLock()
	subject := firstNonEmpty(test.StartedBySubject, test.CreatedBySubject)
	auth := normalizeAuthSettings(tr.settings.Auth)
	projectID := test.ProjectID
	tr.mu.RUnlock()
	accountID, serviceAccount := strings.CutPrefix(subject, "service-account:")
	ctx := context.Background()
	var generation int64
	if !serviceAccount {
		bounded, cancel := context.WithTimeout(ctx, defaultCacheWriteTimeout)
		defer cancel()
		ctx = bounded
		var err error
		auth, generation, err = resolveEntraAuthority(ctx, auth, tr.settingsStore)
		if err != nil {
			return errors.New("live table output authorization is unavailable")
		}
		if isEntraAuth(auth) != isReservedEntraSubject(subject) {
			return errors.New("live table output actor is no longer active")
		}
		if isAuthBypassMode(auth.Mode) && (subject == "dev-mode" || subject == "") {
			return nil
		}
	}
	store, ok := tr.dataPoolStore.(storage.Store)
	if !ok {
		return errors.New("live table output authorization is unavailable")
	}
	var user *AuthenticatedUser
	if serviceAccount {
		account, err := store.GetServiceAccount(accountID)
		if err != nil || account == nil || !account.Active || (account.ExpiresAt != nil && !account.ExpiresAt.After(time.Now())) {
			return errors.New("live table output actor is no longer active")
		}
		if !serviceAccountAllowsScopes(&AuthenticatedServiceAccount{ID: account.ID, Scopes: account.Scopes}, []string{liveTablePersistenceServiceAccountScope}) {
			return errors.New("live table output requires current data pool write scope")
		}
		user = authenticatedUserFromServiceAccount(account)
	} else if isEntraAuth(auth) {
		source, ok := store.(interface {
			ResolveEntraSubjectAccess(context.Context, storage.EntraDirectory, string, time.Time) (*storage.User, error)
		})
		if !ok {
			return errors.New("live table output authorization is unavailable")
		}
		stored, err := source.ResolveEntraSubjectAccess(ctx, entraDirectory(auth, generation), subject, time.Now().UTC())
		if err != nil || stored == nil {
			return errors.New("live table output actor is no longer active")
		}
		user = authenticatedUserFromStoredUser(stored)
	} else {
		stored, err := store.GetUserBySubject(subject)
		if err != nil || stored == nil || !stored.Active {
			return errors.New("live table output actor is no longer active")
		}
		user = authenticatedUserFromStoredUser(stored)
		user.LocalScopeBoundViewer = auth.Mode == authModeLocal
	}
	if user.hasGlobalRole(RoleEditor, RoleProjectAdmin, RoleSystemAdmin) || userHasProjectOrParentRole(store, user, projectID, RoleEditor, RoleProjectAdmin) {
		return nil
	}
	return errors.New("live table output requires current permission to manage project data pools")
}
