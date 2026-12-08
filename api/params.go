package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func ParamUUID(c *gin.Context, name string) (uuid.UUID, Response) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		return uuid.Nil, Abort(http.StatusNotFound)
	}
	return id, nil
}
