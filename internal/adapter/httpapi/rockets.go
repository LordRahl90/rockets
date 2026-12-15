package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"

	"github.com/gin-gonic/gin"
)

// @Summary		List launched rockets
// @Description	Returns every launched rocket; rockets still awaiting launch are hidden. The list can be sorted but not filtered: sort by channel, type, speed, mission, status or launchedAt, ascending or descending.
// @Tags			rockets
// @Produce		json
// @Param			sort	query		string	false	"Field to sort by: channel, type, speed, mission, status or launchedAt"	Enums(channel,type,speed,mission,status,launchedAt)	default(channel)
// @Param			order	query		string	false	"Sort direction: asc or desc"											Enums(asc,desc)										default(asc)
// @Success		200		{array}		rocketResponse
// @Failure		400		{object}	errorResponse
// @Failure		503		{object}	errorResponse
// @Router			/rockets [get]
func (h handlers) listRockets(c *gin.Context) {
	sort, err := usecase.ParseSortField(c.Query("sort"))
	if err != nil {
		c.JSON(http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	order, err := usecase.ParseSortOrder(c.Query("order"))
	if err != nil {
		c.JSON(http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}

	snapshots, err := h.queries.List(c.Request.Context(), usecase.ListOptions{Sort: sort, Order: order})
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "list rockets failed", "error", err)
		c.JSON(http.StatusServiceUnavailable, errorResponse{Error: "rockets could not be loaded, retry later"})
		return
	}

	rockets := make([]rocketResponse, 0, len(snapshots))
	for _, s := range snapshots {
		rockets = append(rockets, newRocketResponse(s))
	}
	c.JSON(http.StatusOK, rockets)
}

// @Summary	Get a launched rocket
// @Tags		rockets
// @Produce	json
// @Param		channel	path		string	true	"Rocket channel"	format(uuid)
// @Success	200		{object}	rocketResponse
// @Failure	400		{object}	errorResponse
// @Failure	404		{object}	errorResponse
// @Failure	503		{object}	errorResponse
// @Router		/rockets/{channel} [get]
func (h handlers) getRocket(c *gin.Context) {
	channel, err := rocket.NewChannel(c.Param("channel"))
	if err != nil {
		c.JSON(http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}

	snapshot, err := h.queries.Get(c.Request.Context(), channel)
	if errors.Is(err, usecase.ErrNotFound) {
		c.JSON(http.StatusNotFound, errorResponse{Error: err.Error()})
		return
	}
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "get rocket failed", "channel", channel.String(), "error", err)
		c.JSON(http.StatusServiceUnavailable, errorResponse{Error: "rocket could not be loaded, retry later"})
		return
	}

	c.JSON(http.StatusOK, newRocketResponse(snapshot))
}

// @Summary	List the messages of a launched rocket
// @Tags		rockets
// @Produce	json
// @Param		channel	path		string	true	"Rocket channel"																format(uuid)
// @Param		page	query		int		false	"Page number; invalid values use 1"												minimum(1)	default(1)
// @Param		limit	query		int		false	"Messages per page; invalid values use 100, larger values are capped at 100"	minimum(1)	maximum(100)	default(100)
// @Success	200		{object}	rocketMessagesResponse
// @Failure	400		{object}	errorResponse
// @Failure	404		{object}	errorResponse
// @Failure	503		{object}	errorResponse
// @Router		/rockets/{channel}/messages [get]
func (h handlers) listRocketMessages(c *gin.Context) {
	channel, err := rocket.NewChannel(c.Param("channel"))
	if err != nil {
		c.JSON(http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	page := usecase.ParsePage(c.Query("page"), c.Query("limit"))
	result, err := h.queries.Messages(c.Request.Context(), channel, page)
	if errors.Is(err, usecase.ErrNotFound) {
		c.JSON(http.StatusNotFound, errorResponse{Error: err.Error()})
		return
	}
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "list rocket messages failed", "channel", channel.String(), "error", err)
		c.JSON(http.StatusServiceUnavailable, errorResponse{Error: "rocket messages could not be loaded, retry later"})
		return
	}

	response, err := newRocketMessagesResponse(result)
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "encode rocket message failed",
			"channel", channel.String(), "error", err)
		c.JSON(http.StatusInternalServerError, errorResponse{Error: "rocket messages could not be encoded"})
		return
	}
	c.JSON(http.StatusOK, response)
}
