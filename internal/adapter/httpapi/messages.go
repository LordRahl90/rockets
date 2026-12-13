package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"rockets/internal/adapter/codec"

	"github.com/gin-gonic/gin"
)

const maxMessageBytes = 1 << 20

// @Summary	Receive a rocket message
// @Tags		messages
// @Accept		json
// @Produce	json
// @Param		message	body		messageRequest	true	"Rocket message"
// @Success	200		{object}	messageResponse
// @Failure	400		{object}	errorResponse
// @Failure	413		{object}	errorResponse
// @Failure	503		{object}	errorResponse
// @Router		/messages [post]
func (h handlers) receiveMessage(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxMessageBytes))
	if err != nil {
		if maxErr, ok := errors.AsType[*http.MaxBytesError](err); ok {
			c.JSON(http.StatusRequestEntityTooLarge, errorResponse{Error: maxErr.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}

	event, err := codec.Decode(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}

	outcome, err := h.receiver.Receive(c.Request.Context(), event)
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "receive message failed", "error", err)
		c.JSON(http.StatusServiceUnavailable, errorResponse{Error: "message could not be stored, retry later"})
		return
	}

	c.JSON(http.StatusOK, messageResponse{Outcome: outcome.String()})
}
