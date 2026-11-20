package api

import "net/http"

const aiAgentChatMaxBodyBytes = 4 << 20 // 4 MiB JSON draft envelope

// aiAgentAPIRouteCatalog registers the admin-configured Runtime settings AI agent
// status, key-storage, connection-test, and advisory chat endpoints.
var aiAgentAPIRouteCatalog = apiRouteCatalog{
	Domain: "ai_agent",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/ai/agent/status", "handleGetAIAgentStatus", viewerGlobalAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetAIAgentStatus)
		}),
		newAuthenticatedAPIRoute(http.MethodPut, "/api/v1/integrations/ai-agent/credentials", "handlePutAIAgentCredentials", withServiceAccountScope(systemAdminAccess(), "settings:manage"), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handlePutAIAgentCredentials)
		}),
		newAuthenticatedAPIRoute(http.MethodDelete, "/api/v1/integrations/ai-agent/credentials", "handleDeleteAIAgentCredentials", withServiceAccountScope(systemAdminAccess(), "settings:manage"), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDeleteAIAgentCredentials)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/integrations/ai-agent/test-connection", "handleTestAIAgentConnection", withServiceAccountScope(systemAdminAccess(), "settings:manage"), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleTestAIAgentConnection)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/ai/agent/chat", "handleAIAgentChat", editorProjectAccessWithBodyLimit(resolveAIAssistanceProjectID, aiAgentChatMaxBodyBytes), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleAIAgentChat)
		}),
	},
}
