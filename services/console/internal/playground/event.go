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
	if e.Kind == KindFinal && e.Encoded != nil {
		_, err := w.Write(e.Encoded) // Stream made this frame with marshalEvent; the reply is not encoded a second time
		return err
	}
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
	// one buffer: the encoder writes the JSON and its line end straight after the prefix, so a final of 1 MiB is held once
	var b bytes.Buffer
	prefix := "event: " + e.Kind + "\ndata: "
	b.WriteString(prefix)
	if err := json.NewEncoder(&b).Encode(v); err != nil { // the same escaping as json.Marshal; Encode ends the line
		return nil, err
	}
	if b.Len()-len(prefix)-1 > limit {
		return nil, ErrEventTooLarge
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}
