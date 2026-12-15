package httpapi

import (
	"encoding/json"
	"time"

	"rockets/internal/adapter/codec"
	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"
)

type messageRequest struct {
	Metadata messageMetadata `json:"metadata"`
	Message  json.RawMessage `json:"message" swaggertype:"object"`
} //	@name	rockets.MessageRequest

type messageMetadata struct {
	Channel       string    `json:"channel" format:"uuid" example:"467cbde6-01a1-5883-b6df-9bb52c2a468d"`
	MessageNumber uint64    `json:"messageNumber" minimum:"1" example:"1"`
	MessageTime   time.Time `json:"messageTime" format:"date-time" example:"2026-12-13T06:42:25.654021466Z"`
	MessageType   string    `json:"messageType" enums:"RocketLaunched,RocketSpeedIncreased,RocketSpeedDecreased,RocketMissionChanged,RocketExploded" example:"RocketLaunched"`
} //	@name	rockets.MessageMetadata

type messageResponse struct {
	Outcome string `json:"outcome" enums:"applied,buffered,duplicate,ignored" example:"applied"`
} //	@name	rockets.MessageResponse

type rocketResponse struct {
	Channel           string    `json:"channel" format:"uuid" example:"467cbde6-01a1-5883-b6df-9bb52c2a468d"`
	Type              string    `json:"type" example:"Thor-Agena"`
	Speed             int64     `json:"speed" minimum:"0" example:"5500"`
	Mission           string    `json:"mission" example:"SKYLAB"`
	Status            string    `json:"status" enums:"IN_FLIGHT,EXPLODED" example:"IN_FLIGHT"`
	ExplosionReason   string    `json:"explosionReason,omitempty" example:"PRESSURE_VESSEL_FAILURE"`
	LaunchedAt        time.Time `json:"launchedAt" format:"date-time" example:"2026-12-13T06:42:25.654021466Z"`
	UpdatedAt         time.Time `json:"updatedAt" format:"date-time" example:"2026-12-13T06:42:26.609052175Z"`
	LastMessageNumber uint64    `json:"lastMessageNumber" example:"2"`
} //	@name	rockets.RocketResponse

type rocketMessageResponse struct {
	MessageNumber uint64          `json:"messageNumber" example:"2"`
	MessageType   string          `json:"messageType" enums:"RocketLaunched,RocketSpeedIncreased,RocketSpeedDecreased,RocketMissionChanged,RocketExploded" example:"RocketSpeedIncreased"`
	MessageTime   time.Time       `json:"messageTime" format:"date-time" example:"2026-12-13T06:42:26.609052175Z"`
	Message       json.RawMessage `json:"message" swaggertype:"object"`
	State         string          `json:"state" enums:"pending,applied,ignored" example:"applied"`
	ReceivedAt    time.Time       `json:"receivedAt" format:"date-time" example:"2026-12-13T06:42:26.7Z"`
	ProcessedAt   *time.Time      `json:"processedAt,omitempty" format:"date-time" example:"2026-12-13T06:42:26.7Z"`
} //	@name	rockets.RocketMessageResponse

type rocketMessagesResponse struct {
	Metadata pageMetadata            `json:"metadata"`
	Data     []rocketMessageResponse `json:"data"`
} //	@name	rockets.RocketMessagesResponse

type pageMetadata struct {
	Page         int   `json:"page" minimum:"1" example:"1"`
	PageSize     int   `json:"pageSize" minimum:"1" maximum:"100" example:"100"`
	TotalRecords int64 `json:"totalRecords" minimum:"0" example:"2091"`
	TotalPages   int64 `json:"totalPages" minimum:"0" example:"21"`
} //	@name	rockets.PageMetadata

const (
	healthOK          = "ok"
	healthUnavailable = "unavailable"
)

type healthResponse struct {
	Status string `json:"status" enums:"ok,unavailable" example:"ok"`
} //	@name	rockets.HealthResponse

type errorResponse struct {
	Error string `json:"error" example:"invalid message: missing metadata"`
} //	@name	rockets.ErrorResponse

func newRocketResponse(s rocket.Snapshot) rocketResponse {
	return rocketResponse{
		Channel:           s.Channel.String(),
		Type:              string(s.Type),
		Speed:             int64(s.Speed),
		Mission:           string(s.Mission),
		Status:            string(s.Status),
		ExplosionReason:   string(s.ExplosionReason),
		LaunchedAt:        s.LaunchedAt,
		UpdatedAt:         s.UpdatedAt,
		LastMessageNumber: uint64(s.LastApplied),
	}
}

func newRocketMessageResponse(r usecase.MessageRecord) (rocketMessageResponse, error) {
	payload, err := codec.EncodePayload(r.Event)
	if err != nil {
		return rocketMessageResponse{}, err
	}
	meta := r.Event.Meta()
	m := rocketMessageResponse{
		MessageNumber: uint64(meta.Number),
		MessageType:   string(r.Event.Kind()),
		MessageTime:   meta.Time,
		Message:       payload,
		State:         string(r.State),
		ReceivedAt:    r.ReceivedAt,
	}
	if !r.ProcessedAt.IsZero() {
		m.ProcessedAt = &r.ProcessedAt
	}
	return m, nil
}

func newRocketMessagesResponse(p usecase.MessagePage) (rocketMessagesResponse, error) {
	data := make([]rocketMessageResponse, 0, len(p.Records))
	for _, record := range p.Records {
		m, err := newRocketMessageResponse(record)
		if err != nil {
			return rocketMessagesResponse{}, err
		}
		data = append(data, m)
	}
	return rocketMessagesResponse{
		Metadata: pageMetadata{
			Page:         p.Page.Number,
			PageSize:     p.Page.Size,
			TotalRecords: p.TotalRecords,
			TotalPages:   p.TotalPages(),
		},
		Data: data,
	}, nil
}
