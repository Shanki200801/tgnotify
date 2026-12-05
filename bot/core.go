// Package bot is a transport-agnostic messaging SDK for webhook bots.
// A bot builds an OutMessage; a Transport (Telegram today) renders and sends
// it, and turns platform webhooks into Incoming events that a Router
// dispatches. Behaviour follows docs/messaging-contract.md.
package bot

import (
	"context"
	"net/http"
)

// Button is an inline button: set exactly one of URL (link) or Action
// (string handed back on tap).
type Button struct {
	Label  string
	URL    string
	Action string
}

// Section is an optional bold heading followed by lines.
type Section struct {
	Heading string
	Lines   []string
}

// OutMessage is a transport-agnostic outgoing message.
type OutMessage struct {
	Title    string
	Sections []Section
	Text     string     // free body after the sections
	Buttons  [][]Button // rows of buttons
	Silent   bool
	HTML     bool // title/headings/lines/text are already markup; don't escape
}

// MessageRef identifies a sent message (one id per chunk).
type MessageRef struct {
	Transport string
	Chat      string
	IDs       []int64
}

// Kind discriminates an Incoming event.
type Kind string

const (
	KindText    Kind = "text"
	KindCommand Kind = "command"
	KindAction  Kind = "action"
)

// Incoming is a parsed webhook event. Text is set for KindText; Name and
// Args for KindCommand; Action, Ref and AckID for KindAction.
type Incoming struct {
	Transport string
	Chat      string
	From      string
	Raw       map[string]interface{}
	Kind      Kind

	Text string

	Name string
	Args string

	Action string
	Ref    MessageRef
	AckID  string
}

// Transport sends messages and parses webhooks for one chat platform.
type Transport interface {
	Name() string
	Send(ctx context.Context, msg OutMessage, chat string) (*MessageRef, error)
	Edit(ctx context.Context, ref MessageRef, msg OutMessage) error
	// Parse verifies the request is authentic; nil for anything not
	// understood or not allowed.
	Parse(r *http.Request) (*Incoming, error)
	// Ack acknowledges a button tap; a no-op for other kinds.
	Ack(ctx context.Context, inc *Incoming, toast string) error
}

// TransportError is the single error type for every transport failure.
type TransportError struct{ Msg string }

func (e *TransportError) Error() string { return e.Msg }
