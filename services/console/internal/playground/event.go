package playground

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// EncodeEvent writes one event of the console's own stream as one server-sent-event frame:
//
//	event: <kind>\n
//	data: <one line of JSON>\n
//	\n
//
// The kind is one of the fixed words, never text from the agent. The JSON comes from json.Marshal, which writes a newline in a string as
// the two characters \n, so no text of an agent can end the frame or start another one. Runtime bytes are never written as frames.
// Nothing is written when the event is over its limit (ErrEventTooLarge) or has an unknown kind.
func EncodeEvent(w io.Writer, e Event) error {
	b, err := marshalEvent(e)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// WriteHeartbeat writes a comment frame. A browser ignores it; a proxy sees traffic.
func WriteHeartbeat(w io.Writer) error {
	_, err := io.WriteString(w, ": hb\n\n")
	return err
}

type (
	startedJSON struct {
		TraceID   string `json:"traceId"`
		ContextID string `json:"contextId,omitempty"`
	}
	modelJSON struct {
		N int `json:"n"`
	}
	toolJSON struct {
		N       int    `json:"n"`
		Name    string `json:"name"`
		Phase   string `json:"phase"`
		Outcome string `json:"outcome,omitempty"`
	}
	textJSON struct {
		Delta string `json:"delta"`
	}
	errorJSON struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
)

func marshalEvent(e Event) ([]byte, error) {
	var v any
	limit := MaxEventBytes
	switch e.Kind {
	case KindStarted:
		v = startedJSON{e.TraceID, e.ContextID}
	case KindModel:
		v = modelJSON{e.N}
	case KindTool:
		v = toolJSON{e.N, e.Name, e.Phase, e.Outcome}
	case KindText:
		v = textJSON{e.Delta}
	case KindFinal:
		v, limit = e.Final, MaxFinalBytes
	case KindError:
		v = errorJSON{e.Code, e.Message}
	default:
		return nil, fmt.Errorf("unknown event kind %q", e.Kind)
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, ErrEventTooLarge
	}
	var b bytes.Buffer
	b.Grow(len(data) + 32)
	b.WriteString("event: " + e.Kind + "\ndata: ")
	b.Write(data)
	b.WriteString("\n\n")
	return b.Bytes(), nil
}
