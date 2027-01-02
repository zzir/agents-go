package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
)

// ProviderTypeList responds with the registered provider backends' machine
// facts (auth modes, unsupported request features).
//
//	@Summary		List provider types
//	@Description	Lists the API formats available for a provider's type field. Agents and fallbacks select the saved provider by provider_id. Each entry lists additional auth modes and unsupported request features.
//	@Tags			providers
//	@Produce		json
//	@Success		200	{array}	providers.TypeInfo
//	@Security		BearerAuth
//	@ID				listProviderTypes
//	@Router			/provider-types [get]
func ProviderTypeList(c *gin.Context) error {
	c.JSON(http.StatusOK, providers.Types())
	return nil
}
