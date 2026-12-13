package codec

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"rockets/internal/domain/rocket"
)

var (
	ErrInvalidMessage     = errors.New("invalid message")
	ErrUnknownMessageType = errors.New("unknown message type")
)

type envelope struct {
	Metadata *metadata       `json:"metadata"`
	Message  json.RawMessage `json:"message"`
}

type metadata struct {
	Channel       string    `json:"channel"`
	MessageNumber uint64    `json:"messageNumber"`
	MessageTime   time.Time `json:"messageTime"`
	MessageType   string    `json:"messageType"`
}

type launchedPayload struct {
	Type        string `json:"type"`
	LaunchSpeed *int64 `json:"launchSpeed"`
	Mission     string `json:"mission"`
}

type speedPayload struct {
	By *int64 `json:"by"`
}

type missionPayload struct {
	NewMission string `json:"newMission"`
}

type explodedPayload struct {
	Reason string `json:"reason"`
}

func Decode(data []byte) (rocket.Event, error) {
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	if env.Metadata == nil {
		return nil, fmt.Errorf("%w: missing metadata", ErrInvalidMessage)
	}
	if len(env.Message) == 0 || string(env.Message) == "null" {
		return nil, fmt.Errorf("%w: missing message", ErrInvalidMessage)
	}
	meta, err := decodeMetadata(*env.Metadata)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	event, err := decodePayload(rocket.Kind(env.Metadata.MessageType), meta, env.Message)
	if err != nil {
		if errors.Is(err, ErrUnknownMessageType) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidMessage, env.Metadata.MessageType, err)
	}
	return event, nil
}

func Encode(e rocket.Event) ([]byte, error) {
	payload, err := encodePayload(e)
	if err != nil {
		return nil, err
	}
	meta := e.Meta()
	return json.Marshal(envelope{
		Metadata: &metadata{
			Channel:       meta.Channel.String(),
			MessageNumber: uint64(meta.Number),
			MessageTime:   meta.Time,
			MessageType:   string(e.Kind()),
		},
		Message: payload,
	})
}

func EncodeList(events []rocket.Event) ([]byte, error) {
	items := make([]json.RawMessage, 0, len(events))
	for _, e := range events {
		data, err := Encode(e)
		if err != nil {
			return nil, err
		}
		items = append(items, data)
	}
	return json.Marshal(items)
}

func DecodeList(data []byte) ([]rocket.Event, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	events := make([]rocket.Event, 0, len(items))
	for _, item := range items {
		e, err := Decode(item)
		if err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, nil
}

func decodeMetadata(m metadata) (rocket.Metadata, error) {
	channel, err := rocket.NewChannel(m.Channel)
	if err != nil {
		return rocket.Metadata{}, err
	}
	number, err := rocket.NewMessageNumber(m.MessageNumber)
	if err != nil {
		return rocket.Metadata{}, err
	}
	return rocket.NewMetadata(channel, number, m.MessageTime)
}

func decodePayload(kind rocket.Kind, meta rocket.Metadata, raw json.RawMessage) (rocket.Event, error) {
	switch kind {
	case rocket.KindLaunched:
		return decodeLaunched(meta, raw)
	case rocket.KindSpeedIncreased:
		by, err := decodeSpeed(raw)
		if err != nil {
			return nil, err
		}
		return rocket.SpeedIncreased{Metadata: meta, By: by}, nil
	case rocket.KindSpeedDecreased:
		by, err := decodeSpeed(raw)
		if err != nil {
			return nil, err
		}
		return rocket.SpeedDecreased{Metadata: meta, By: by}, nil
	case rocket.KindMissionChanged:
		return decodeMissionChanged(meta, raw)
	case rocket.KindExploded:
		return decodeExploded(meta, raw)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownMessageType, kind)
	}
}

func decodeLaunched(meta rocket.Metadata, raw json.RawMessage) (rocket.Event, error) {
	var p launchedPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	rocketType, err := rocket.NewRocketType(p.Type)
	if err != nil {
		return nil, err
	}
	if p.LaunchSpeed == nil {
		return nil, fmt.Errorf("%w: missing launchSpeed", rocket.ErrInvalidSpeed)
	}
	speed, err := rocket.NewSpeed(*p.LaunchSpeed)
	if err != nil {
		return nil, err
	}
	mission, err := rocket.NewMission(p.Mission)
	if err != nil {
		return nil, err
	}
	return rocket.Launched{Metadata: meta, Type: rocketType, LaunchSpeed: speed, Mission: mission}, nil
}

func decodeSpeed(raw json.RawMessage) (rocket.Speed, error) {
	var p speedPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return 0, err
	}
	if p.By == nil {
		return 0, fmt.Errorf("%w: missing by", rocket.ErrInvalidSpeed)
	}
	return rocket.NewSpeed(*p.By)
}

func decodeMissionChanged(meta rocket.Metadata, raw json.RawMessage) (rocket.Event, error) {
	var p missionPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	mission, err := rocket.NewMission(p.NewMission)
	if err != nil {
		return nil, err
	}
	return rocket.MissionChanged{Metadata: meta, NewMission: mission}, nil
}

func decodeExploded(meta rocket.Metadata, raw json.RawMessage) (rocket.Event, error) {
	var p explodedPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	reason, err := rocket.NewExplosionReason(p.Reason)
	if err != nil {
		return nil, err
	}
	return rocket.Exploded{Metadata: meta, Reason: reason}, nil
}

func encodePayload(e rocket.Event) (json.RawMessage, error) {
	switch ev := e.(type) {
	case rocket.Launched:
		speed := int64(ev.LaunchSpeed)
		return json.Marshal(launchedPayload{Type: string(ev.Type), LaunchSpeed: &speed, Mission: string(ev.Mission)})
	case rocket.SpeedIncreased:
		by := int64(ev.By)
		return json.Marshal(speedPayload{By: &by})
	case rocket.SpeedDecreased:
		by := int64(ev.By)
		return json.Marshal(speedPayload{By: &by})
	case rocket.MissionChanged:
		return json.Marshal(missionPayload{NewMission: string(ev.NewMission)})
	case rocket.Exploded:
		return json.Marshal(explodedPayload{Reason: string(ev.Reason)})
	default:
		return nil, fmt.Errorf("%w: %T", ErrUnknownMessageType, e)
	}
}
