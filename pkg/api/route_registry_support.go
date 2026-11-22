package api

import "net/http"

const (
	maxAdminSupportRequestBodyBytes     int64 = 65536
	maxAdminSupportCredentialsBodyBytes int64 = 8192
	maxAdminSupportMutationBodyBytes    int64 = 4096
)

func withMaxBodyBytes(req accessRequirement, maxBytes int64) accessRequirement {
	req.MaxBodyBytes = maxBytes
	return req
}

// adminSupportAPIRouteCatalog registers the operator/agent support status and
// submission endpoints alongside the system-administrator credential, test,
// triage inbox, and delivery retry endpoints.
var adminSupportAPIRouteCatalog = apiRouteCatalog{
	Domain: "admin_support",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(
			http.MethodGet,
			"/api/v1/support/status",
			"handleGetSupportStatus",
			accessRequirement{AuthenticatedOnly: true, ServiceAccountScope: "read"},
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleGetSupportStatus)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodPost,
			"/api/v1/support/requests",
			"handleCreateSupportRequest",
			accessRequirement{AuthenticatedOnly: true, ServiceAccountScope: "write", MaxBodyBytes: maxAdminSupportRequestBodyBytes},
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleCreateSupportRequest)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodPut,
			"/api/v1/integrations/admin-support/credentials",
			"handlePutAdminSupportCredentials",
			withMaxBodyBytes(withServiceAccountScope(systemAdminAccess(), "settings:manage"), maxAdminSupportCredentialsBodyBytes),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handlePutAdminSupportCredentials)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodDelete,
			"/api/v1/integrations/admin-support/credentials",
			"handleDeleteAdminSupportCredentials",
			withServiceAccountScope(systemAdminAccess(), "settings:manage"),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleDeleteAdminSupportCredentials)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodPost,
			"/api/v1/system/settings/admin-support/test",
			"handleTestAdminSupportWebhook",
			withMaxBodyBytes(withServiceAccountScope(systemAdminAccess(), "settings:manage"), maxAdminSupportMutationBodyBytes),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleTestAdminSupportWebhook)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodGet,
			"/api/v1/system/support/requests",
			"handleListAdminSupportRequests",
			withServiceAccountScope(systemAdminAccess(), "settings:manage"),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleListAdminSupportRequests)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodGet,
			"/api/v1/system/support/requests/{id}",
			"handleGetAdminSupportRequest",
			withServiceAccountScope(systemAdminAccess(), "settings:manage"),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleGetAdminSupportRequest)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodPatch,
			"/api/v1/system/support/requests/{id}",
			"handleUpdateAdminSupportRequest",
			withMaxBodyBytes(withServiceAccountScope(systemAdminAccess(), "settings:manage"), maxAdminSupportMutationBodyBytes),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleUpdateAdminSupportRequest)
			},
		),
		newAuthenticatedAPIRoute(
			http.MethodPost,
			"/api/v1/system/support/requests/{id}/retry",
			"handleRetryAdminSupportDelivery",
			withMaxBodyBytes(withServiceAccountScope(systemAdminAccess(), "settings:manage"), maxAdminSupportMutationBodyBytes),
			func(s *Server) http.Handler {
				return http.HandlerFunc(s.handleRetryAdminSupportDelivery)
			},
		),
	},
}
