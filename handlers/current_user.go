package handlers

import (
	"lunchorder/models"
	"lunchorder/repository"
	"net/http"

	"github.com/gin-gonic/gin"
)

func currentUser(context *gin.Context) (*repository.User, bool) {
	value, exists := context.Get("user")
	if exists {
		if user, ok := value.(*repository.User); ok && user != nil {
			return user, true
		}
	}

	context.AbortWithStatusJSON(http.StatusUnauthorized, models.ApiResult{
		StatusCode: http.StatusUnauthorized,
		Error:      "unauthorized",
	})
	return nil, false
}
