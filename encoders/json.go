package encoders

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/ws"
)

const jsonEncoderID = "json"

type JSON struct {
}

// MarshalJSON encodes outgoing data with the protocol's existing JSON semantics.
func MarshalJSON(msg any) ([]byte, error) {
	return jsonv2.Marshal(msg, json.DefaultOptionsV1())
}

func ToJSON[T any](msg T) []byte {
	payload, err := MarshalJSON(&msg)
	if err != nil {
		panic(fmt.Sprintf("😲 Failed to build JSON for %v: %v", msg, err))
	}
	return payload
}

func (JSON) ID() string {
	return jsonEncoderID
}

func (JSON) Encode(msg EncodedMessage) (*ws.SentFrame, error) {
	b, err := MarshalJSON(&msg)
	if err != nil {
		panic("Failed to build JSON 😲")
	}
	return &ws.SentFrame{FrameType: ws.TextFrame, Payload: b}, nil
}

func (JSON) EncodeTransmission(msg string) (*ws.SentFrame, error) {
	return &ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte(msg)}, nil
}

func (JSON) Decode(raw []byte) (*common.Message, error) {
	msg := &common.Message{}

	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, err
	}

	return msg, nil
}
