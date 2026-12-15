package httpapi

import (
	_ "embed"
	"net/http"

	"rockets/internal/adapter/httpapi/docs"

	"github.com/gin-gonic/gin"
)

//go:embed scalar.html
var apiReferencePage []byte

func apiReference(c *gin.Context) {
	c.Data(http.StatusOK, "text/html; charset=utf-8", apiReferencePage)
}

func redirectToDocs(c *gin.Context) {
	c.Redirect(http.StatusMovedPermanently, "/docs")
}

func apiSpec(c *gin.Context) {
	c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(docs.SwaggerInfo.ReadDoc()))
}
