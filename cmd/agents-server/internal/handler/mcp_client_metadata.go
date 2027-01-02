package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
)

// MCPClientMetadataURL uses only the configured public origin. Host and
// forwarding headers must never influence the OAuth client identity.
func MCPClientMetadataURL(baseURL string) string {
	origin, err := server.NormalizeBaseURL(baseURL)
	if err != nil || !strings.HasPrefix(origin, "https://") {
		return ""
	}
	return origin + server.APIPrefix + mcpClientMetadataPath
}

type mcpClientMetadata struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// ClientMetadata serves the workbench's public OAuth client ID metadata document.
//
//	@Summary		Get the MCP OAuth client ID metadata document
//	@Description	Available without authentication when the workbench has an HTTPS public base URL. Contains the public client ID and callback, independent of individual MCP connections.
//	@Tags			mcp-servers
//	@Produce		json
//	@Success		200	{object}	mcpClientMetadata
//	@Failure		404	{object}	ErrorResponse
//	@ID				getMcpClientMetadata
//	@Router			/mcp-servers/oauth/client-metadata.json [get]
func (h *McpServerHandler) ClientMetadata(c *gin.Context) error {
	id := MCPClientMetadataURL(h.baseURL)
	if id == "" {
		return errNotFound
	}
	c.JSON(http.StatusOK, mcpClientMetadata{
		ClientID:                id,
		ClientName:              "agents-go",
		RedirectURIs:            []string{mcpCallbackURL(h.baseURL)},
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
	})
	return nil
}
