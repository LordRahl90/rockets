package httpapi

import (
	"encoding/json"
	"time"

	"rockets/internal/adapter/codec"
	"rockets/internal/app"
	"rockets/internal/domain/rocket"
)

type messageRequest struct {
	Metadata messageMetadata `json:"metadata"`
	Message  json.RawMessage `json:"message" swaggertype:"object"`
}

type messageMetadata struct {
	Channel       string    `json:"channel" format:"uuid" example:"467cbde6-01a1-5883-b6df-9bb52c2a468d"`
	MessageNumber uint64    `json:"messageNumber" minimum:"1" example:"1"`
	MessageTime   time.Time `json:"messageTime" format:"date-time" example:"2026-12-13T06:42:25.654021466Z"`
	MessageType   string    `json:"messageType" enums:"RocketLaunched,RocketSpeedIncreased,RocketSpeedDecreased,RocketMissionChanged,RocketExploded" example:"RocketLaunched"`
}

type messageResponse struct {
	Outcome string `json:"outcome" enums:"applied,buffered,duplicate,ignored" example:"applied"`
}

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
}

type rocketMessageResponse struct {
	MessageNumber uint64          `json:"messageNumber" example:"2"`
	MessageType   string          `json:"messageType" enums:"RocketLaunched,RocketSpeedIncreased,RocketSpeedDecreased,RocketMissionChanged,RocketExploded" example:"RocketSpeedIncreased"`
	MessageTime   time.Time       `json:"messageTime" format:"date-time" example:"2026-12-13T06:42:26.609052175Z"`
	Message       json.RawMessage `json:"message" swaggertype:"object"`
	State         string          `json:"state" enums:"pending,applied,ignored" example:"applied"`
	ReceivedAt    time.Time       `json:"receivedAt" format:"date-time" example:"2026-12-13T06:42:26.7Z"`
	ProcessedAt   *time.Time      `json:"processedAt,omitempty" format:"date-time" example:"2026-12-13T06:42:26.7Z"`
}

type errorResponse struct {
	Error string `json:"error" example:"invalid message: missing metadata"`
}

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

func newRocketMessageResponse(r app.MessageRecord) (rocketMessageResponse, error) {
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
