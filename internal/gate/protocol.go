package gate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// ProtocolVersion is the version of the pipe's messages.
const ProtocolVersion = 1

// MaxLine bounds one message on the pipe.
const MaxLine = 64 << 10

// Error keys a response carries. They point into the catalog
// (i18n/de.toml, t22), so the gate holds no German text of its own.
const (
	ErrKeyNotAllowed     = "fernwartung.fehler.nicht_erlaubt"
	ErrKeyUnknownCommand = "fernwartung.fehler.unbekannter_befehl"
	ErrKeyVersion        = "fernwartung.fehler.version"
	ErrKeyMalformed      = "fernwartung.fehler.unlesbar"
	ErrKeyModeNotOffered = "fernwartung.fehler.modus_nicht_angeboten"
	ErrKeyNotInstalled   = "fernwartung.fehler.nicht_eingerichtet"
	ErrKeyInternal       = "fernwartung.fehler.intern"
)

// Request is one command on the pipe, one JSON line.
type Request struct {
	V    int               `json:"v"`
	Cmd  Command           `json:"cmd"`
	Args map[string]string `json:"args,omitempty"`
}

// Response is the gate's answer, one JSON line.
type Response struct {
	V       int    `json:"v"`
	OK      bool   `json:"ok"`
	ErrKey  string `json:"err_key,omitempty"`
	State   State  `json:"state"`
	Mode    Mode   `json:"mode"`
	Offered []Mode `json:"offered,omitempty"`
	Address string `json:"address,omitempty"` // her form of address (du|sie), for her helper's texts
	Granted bool   `json:"granted"`           // access granted by the record, even if the watch is not healthy yet
	// Healthy: the watch has read the machine since the gate started and
	// reports healthy. Until then the state is zu whatever the record says,
	// so setup believes a zu only from a healthy gate.
	Healthy bool    `json:"healthy"`
	Banner  *Banner `json:"banner,omitempty"`
	// Notices: the oldest NoticePage pending notices for her "Jules war
	// verbunden" window; NoticesTotal counts all. absence-ack count=<n>
	// acknowledges the oldest n.
	Notices      []Visit `json:"notices,omitempty"`
	NoticesTotal int     `json:"notices_total,omitempty"`
	// History (only on "history"): a page of visits, newest first, with
	// the total and the newest AdminPage commands of other administrators.
	History      []Visit       `json:"history,omitempty"`
	HistoryTotal int           `json:"history_total,omitempty"`
	AdminActions []AdminAction `json:"admin_actions,omitempty"`
	Drift        []Drift       `json:"drift,omitempty"` // "Achtung: Die Fernwartung wurde verändert"
}

// Banner is what her banner shows while a connection is active.
type Banner struct {
	Since time.Time `json:"since"`
	Conns int       `json:"conns"`
}

// WriteRequest writes one request line.
func WriteRequest(w io.Writer, r Request) error {
	r.V = ProtocolVersion
	return writeLine(w, r)
}

// WriteResponse writes one response line.
func WriteResponse(w io.Writer, r Response) error {
	r.V = ProtocolVersion
	return writeLine(w, r)
}

func writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b)+1 > MaxLine {
		return fmt.Errorf("message of %d bytes exceeds %d", len(b)+1, MaxLine)
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// ErrLineTooLong: a peer sent more than MaxLine bytes without a newline.
var ErrLineTooLong = errors.New("line exceeds MaxLine")

// ReadLine reads one line of at most MaxLine bytes.
func ReadLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > MaxLine {
			return nil, ErrLineTooLong
		}
		if err == nil {
			return bytes.TrimRight(buf, "\r\n"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			return bytes.TrimRight(buf, "\r\n"), nil
		}
		return nil, err
	}
}

// ParseRequest decodes and checks one request line. On failure it returns
// the error key to answer with.
func ParseRequest(line []byte) (Request, string) {
	var r Request
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Request{}, ErrKeyMalformed
	}
	if r.V != ProtocolVersion {
		return Request{}, ErrKeyVersion
	}
	if !r.Cmd.Known() {
		return Request{}, ErrKeyUnknownCommand
	}
	return r, ""
}

// ParseResponse decodes one response line.
func ParseResponse(line []byte) (Response, error) {
	var r Response
	if err := json.Unmarshal(line, &r); err != nil {
		return Response{}, err
	}
	if r.V != ProtocolVersion {
		return Response{}, fmt.Errorf("response version %d, want %d", r.V, ProtocolVersion)
	}
	return r, nil
}
