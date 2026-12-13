// Package anthropic defines the validated Anthropic Messages wire model used by
// the proxy boundary.
package anthropic

import (
	"encoding/json"
	"fmt"
)

// MessageRequest is one decoded Anthropic Messages request. Ordered content is
// represented by slices; raw JSON remains available wherever tolerant decoding
// may need a later translation warning.
type MessageRequest struct {
	Model         string
	MaxTokens     int64
	Messages      []Message
	System        []ContentBlock
	Tools         []Tool
	ToolChoice    *ToolChoice
	Thinking      *ThinkingConfig
	OutputConfig  *OutputConfig
	StopSequences []string
	Temperature   *float64
	TopP          *float64
	Stream        bool
	Metadata      *Metadata
	CacheControl  *CacheControl
	Extra         map[string]json.RawMessage
}

// Message is one user or assistant turn.
type Message struct {
	UnknownFields int `json:"-"`
	Role          string
	Content       []ContentBlock
	Raw           json.RawMessage
}

// ContentBlock is the ordered content union. Unknown and server-side variants
// retain their original Type and Raw so translation can map or warn later.
type ContentBlock struct {
	UnknownFields    int `json:"-"`
	Type             string
	Text             *TextBlock
	Image            *ImageBlock
	Audio            *AudioBlock
	Document         *DocumentBlock
	SearchResult     *SearchResultBlock
	ToolUse          *ToolUseBlock
	ToolResult       *ToolResultBlock
	Thinking         *ThinkingBlock
	RedactedThinking *RedactedThinkingBlock
	Raw              json.RawMessage
}

// Unknown reports whether a block has no locally decoded semantic variant.
func (b ContentBlock) Unknown() bool {
	return b.Text == nil && b.Image == nil && b.Audio == nil && b.Document == nil && b.SearchResult == nil && b.ToolUse == nil && b.ToolResult == nil && b.Thinking == nil && b.RedactedThinking == nil
}

type TextBlock struct {
	Text         string
	CacheControl *CacheControl
}

// AudioBlock is the Clodex inline-audio extension for audio-capable models.
type AudioBlock struct {
	Source       DocumentSource
	CacheControl *CacheControl
}

type ImageBlock struct {
	Source       ImageSource
	CacheControl *CacheControl
}

type ImageSource struct {
	UnknownFields int `json:"-"`
	Type          string
	MediaType     string
	Data          string
	URL           string
}

type DocumentBlock struct {
	Source       DocumentSource `json:"source"`
	Title        string         `json:"title,omitempty"`
	CacheControl *CacheControl  `json:"cache_control,omitempty"`
}

type DocumentSource struct {
	UnknownFields int    `json:"-"`
	Type          string `json:"type"`
	MediaType     string `json:"media_type,omitempty"`
	Data          string `json:"data,omitempty"`
	URL           string `json:"url,omitempty"`
}

type SearchResultBlock struct {
	Source       string         `json:"source"`
	Title        string         `json:"title"`
	Content      []ContentBlock `json:"content"`
	CacheControl *CacheControl  `json:"cache_control,omitempty"`
}

type ToolUseBlock struct {
	ID           string
	Name         string
	Input        json.RawMessage
	CacheControl *CacheControl
}

type ToolResultBlock struct {
	ToolUseID    string
	Content      []ContentBlock
	IsError      *bool
	CacheControl *CacheControl
}

type ThinkingBlock struct {
	Thinking  string
	Signature string
}

type RedactedThinkingBlock struct {
	Data string
}

// Tool represents either a decoded custom tool or an opaque server tool.
type Tool struct {
	UnknownFields int `json:"-"`
	Type          string
	Name          string
	Description   string
	InputSchema   json.RawMessage
	Strict        bool
	CacheControl  *CacheControl
	Unknown       bool
	Raw           json.RawMessage
}

type ToolChoice struct {
	UnknownFields          int `json:"-"`
	Type                   string
	Name                   string
	DisableParallelToolUse *bool
	Raw                    json.RawMessage
}

type ThinkingConfig struct {
	UnknownFields int `json:"-"`
	Type          string
	BudgetTokens  int64
	Display       string
	Raw           json.RawMessage
}

type OutputConfig struct {
	UnknownFields int `json:"-"`
	Effort        string
	Format        *JSONOutputFormat
	Raw           json.RawMessage
}

type JSONOutputFormat struct {
	UnknownFields int `json:"-"`
	Schema        json.RawMessage
	Raw           json.RawMessage
}

type Metadata struct {
	UserID string
	Raw    json.RawMessage
}

type CacheControl struct {
	UnknownFields int `json:"-"`
	Type          string
	TTL           string
	Raw           json.RawMessage
}

// ErrorResponse is the Anthropic JSON error envelope.
type ErrorResponse struct {
	Type  string      `json:"type"`
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// RequestError is a decoder/validation failure ready for an HTTP handler.
type RequestError struct {
	StatusCode int
	Response   ErrorResponse
}

func (e *RequestError) Error() string {
	return fmt.Sprintf("anthropic request: %s", e.Response.Error.Message)
}
