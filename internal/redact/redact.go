// Package redact removes credentials and account identifiers from wire data
// before it is written to logs, captures, or diagnostic dumps.
package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Marker is the only replacement value emitted for sensitive data.
const Marker = "<redacted>"

var (
	cookieHeaderPattern     = regexp.MustCompile(`(?im)(^[ \t]*(?:set-)?cookie:[ \t]*)[^\r\n]+`)
	emailPattern            = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}\b`)
	authorizationPattern    = regexp.MustCompile(`(?i)(\b(?:bearer|authorization:[ \t]*basic)[ \t]+)[A-Za-z0-9._~+/\-=]+`)
	jwtPattern              = regexp.MustCompile(`[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
	apiKeyPattern           = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)
	credentialPathPattern   = regexp.MustCompile(`(?i)(?:~[/\\]|\$HOME[/\\]|[A-Za-z]:[/\\]|[/\\.][/\\]|[/\\])[^\s"'<>]*(?:auth\.json|models_cache(?:\.clodex)?\.json)`)
	textDoubleQuotedPattern = regexp.MustCompile(textSecretPrefix + `"[^"\r\n]*"`)
	textSingleQuotedPattern = regexp.MustCompile(textSecretPrefix + `'[^'\r\n]*'`)
	textBarePattern         = regexp.MustCompile(textSecretPrefix + `[^\s,;&"']+`)
)

const textSecretPrefix = `(?i)(^|[^A-Za-z0-9])((?:"|')?(?:token|auth[-_]?token|session[-_]?token|access[-_]?token|refresh[-_]?token|id[-_]?token|api[-_]?key|cookie|set[-_]?cookie|(?:(?:chatgpt|openai)[-_]?)?account[-_]?id|email|client[-_]?secret|password|code[-_]?verifier|authorization[-_]?code|device[-_]?auth[-_]?id|user[-_]?code|encrypted[-_]?content)(?:"|')?[ \t]*[:=][ \t]*)`

var sensitiveFieldNames = map[string]struct{}{
	"accesstoken":        {},
	"refreshtoken":       {},
	"idtoken":            {},
	"token":              {},
	"authtoken":          {},
	"sessiontoken":       {},
	"authorization":      {},
	"proxyauthorization": {},
	"apikey":             {},
	"clientsecret":       {},
	"codeverifier":       {},
	"authorizationcode":  {},
	"deviceauthid":       {},
	"usercode":           {},
	"cookie":             {},
	"setcookie":          {},
	"accountid":          {},
	"chatgptaccountid":   {},
	"openaiaccountid":    {},
	"email":              {},
	"password":           {},
	"encryptedcontent":   {},
	"audiourl":           {},
	"imageurl":           {},
	"fileurl":            {},
	"filedata":           {},
}

var extraSensitiveQueryNames = map[string]struct{}{
	"code":                {},
	"state":               {},
	"oauthverifier":       {},
	"oauthconsumersecret": {},
}

// Headers returns a deep clone of source with sensitive header values replaced.
// Bearer credentials and JWTs in otherwise nonsensitive values are also removed.
func Headers(source http.Header) http.Header {
	if source == nil {
		return nil
	}

	clone := make(http.Header, len(source))
	for name, values := range source {
		clone[name] = make([]string, len(values))
		if sensitiveHeaderName(name) {
			for i := range values {
				clone[name][i] = Marker
			}
			continue
		}
		for i, value := range values {
			if urlHeaderName(name) {
				clone[name][i] = redactURLHeader(value)
				continue
			}
			clone[name][i] = Text(value)
		}
	}
	return clone
}

// URL returns a copy of source with credentials and sensitive query values
// removed. Source and its Userinfo are not mutated.
func URL(source *url.URL) *url.URL {
	if source == nil {
		return nil
	}

	clone := *source
	if source.User != nil {
		if _, hasPassword := source.User.Password(); hasPassword {
			clone.User = url.UserPassword(Marker, Marker)
		} else {
			clone.User = url.User(Marker)
		}
	}

	query := source.Query()
	for name, values := range query {
		if sensitiveQueryName(name) {
			for i := range values {
				values[i] = Marker
			}
			query[name] = values
			continue
		}
		for i, value := range values {
			values[i] = Text(value)
		}
		query[name] = values
	}
	clone.RawQuery = query.Encode()
	clone.Path = Text(clone.Path)
	clone.RawPath = Text(clone.RawPath)
	clone.Fragment = Text(clone.Fragment)
	clone.RawFragment = Text(clone.RawFragment)
	clone.Opaque = Text(clone.Opaque)
	return &clone
}

// JSON recursively redacts sensitive object fields, Bearer credentials, and
// JWTs. Malformed input returns an error and no substitute output.
func JSON(source []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(source))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode JSON for redaction: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("decode JSON for redaction: trailing JSON value")
		}
		return nil, fmt.Errorf("decode JSON for redaction: trailing data: %w", err)
	}

	value = redactJSONValue(value)
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("encode redacted JSON: %w", err)
	}
	return bytes.TrimSuffix(output.Bytes(), []byte{'\n'}), nil
}

// Text removes credentials, email addresses and auth paths while leaving
// benign dotted versions, IP addresses, and ordinary dotted text unchanged.
func Text(source string) string {
	redacted := cookieHeaderPattern.ReplaceAllString(source, "${1}"+Marker)
	redacted = textDoubleQuotedPattern.ReplaceAllString(redacted, "${1}${2}\""+Marker+"\"")
	redacted = textSingleQuotedPattern.ReplaceAllString(redacted, "${1}${2}'"+Marker+"'")
	redacted = textBarePattern.ReplaceAllString(redacted, "${1}${2}"+Marker)
	redacted = authorizationPattern.ReplaceAllString(redacted, "${1}"+Marker)
	redacted = apiKeyPattern.ReplaceAllString(redacted, Marker)
	redacted = credentialPathPattern.ReplaceAllString(redacted, Marker)
	return emailPattern.ReplaceAllString(redactJWTs(redacted), Marker)
}

// SSE redacts each SSE frame while preserving fields, blank event delimiters,
// and the input's exact LF or CRLF framing.
func SSE(source []byte) []byte {
	if len(source) == 0 {
		return []byte{}
	}

	var output bytes.Buffer
	output.Grow(len(source))
	frameStart, offset := 0, 0
	for line := range bytes.Lines(source) {
		if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
			redactSSEFrame(&output, source[frameStart:offset])
			output.Write(line)
			frameStart = offset + len(line)
		}
		offset += len(line)
	}
	redactSSEFrame(&output, source[frameStart:])
	return output.Bytes()
}

// The decoder creates a private tree for each call, safe to redact in place.
func redactJSONValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		// Output tokens and tool arguments can split credentials across
		// frames. Keep event metadata and redact the complete done event
		// normally, but never persist the individual fragments.
		event, _ := typed["type"].(string)
		for name, child := range typed {
			if SensitiveName(name) || (name == "delta" && strings.HasSuffix(event, ".delta")) {
				typed[name] = Marker
			} else {
				typed[name] = redactJSONValue(child)
			}
		}
		return typed
	case []any:
		for i, child := range typed {
			typed[i] = redactJSONValue(child)
		}
		return typed
	case string:
		return Text(typed)
	default:
		return value
	}
}

func redactSSEFrame(output *bytes.Buffer, frame []byte) {
	var joined bytes.Buffer
	dataLines := 0
	for line := range bytes.Lines(frame) {
		if prefix := sseDataPrefix(line); prefix > 0 {
			if dataLines > 0 {
				joined.WriteByte('\n')
			}
			joined.Write(trimSSELineEnding(line[prefix:]))
			dataLines++
		}
	}
	var payload []byte
	if dataLines > 0 {
		trimmed := bytes.TrimSpace(joined.Bytes())
		structured := bytes.HasPrefix(trimmed, []byte("{")) ||
			(bytes.HasPrefix(trimmed, []byte("[")) && !bytes.Equal(trimmed, []byte("[DONE]")))
		switch {
		case json.Valid(joined.Bytes()):
			payload, _ = JSON(joined.Bytes())
		case dataLines > 1 || structured:
			payload = []byte(Marker)
		default:
			payload = []byte(Text(joined.String()))
		}
	}
	for line := range bytes.Lines(frame) {
		prefix := sseDataPrefix(line)
		if prefix == 0 {
			output.WriteString(Text(string(line)))
			continue
		}
		output.Write(line[:prefix])
		output.Write(payload)
		output.Write(line[len(trimSSELineEnding(line)):])
		payload = nil
	}
}

func sseDataPrefix(line []byte) int {
	if bytes.HasPrefix(line, []byte("data: ")) {
		return len("data: ")
	}
	if bytes.HasPrefix(line, []byte("data:")) {
		return len("data:")
	}
	return 0
}

func trimSSELineEnding(line []byte) []byte {
	return bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
}

func redactJWTs(source string) string {
	indices := jwtPattern.FindAllStringIndex(source, -1)
	if len(indices) == 0 {
		return source
	}

	var output strings.Builder
	output.Grow(len(source))
	last := 0
	for _, bounds := range indices {
		candidate := source[bounds[0]:bounds[1]]
		if jwtHasAdjacentSegment(source, bounds[0], bounds[1]) || !isJWT(candidate) {
			continue
		}
		output.WriteString(source[last:bounds[0]])
		output.WriteString(Marker)
		last = bounds[1]
	}
	if last == 0 {
		return source
	}
	output.WriteString(source[last:])
	return output.String()
}

func jwtHasAdjacentSegment(source string, start, end int) bool {
	if start > 1 && source[start-1] == '.' && isBase64URLByte(source[start-2]) {
		return true
	}
	return end+1 < len(source) && source[end] == '.' && isBase64URLByte(source[end+1])
}

func isJWT(candidate string) bool {
	segments := strings.Split(candidate, ".")
	if len(segments) != 3 {
		return false
	}
	for _, encoded := range segments[:2] {
		decoded, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil {
			return false
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(decoded, &object); err != nil || object == nil {
			return false
		}
	}
	return true
}

func urlHeaderName(name string) bool {
	return strings.EqualFold(name, "Location") || strings.EqualFold(name, "Referer")
}

func redactURLHeader(value string) string {
	parsed, err := url.Parse(value)
	if err != nil {
		return Text(value)
	}
	return URL(parsed).String()
}

func sensitiveHeaderName(name string) bool {
	normalized := normalizeName(name)
	if _, sensitive := sensitiveFieldNames[normalized]; sensitive {
		return true
	}
	return sensitiveNameSuffix(normalized)
}

// SensitiveName reports whether a structured field name identifies a
// credential or account secret. Generic "code" is intentionally excluded so
// OAuth backend error codes remain available for failure classification.
func SensitiveName(name string) bool {
	normalized := normalizeName(name)
	_, sensitive := sensitiveFieldNames[normalized]
	return sensitive || sensitiveNameSuffix(normalized)
}

func sensitiveQueryName(name string) bool {
	normalized := normalizeName(name)
	if _, sensitive := sensitiveFieldNames[normalized]; sensitive {
		return true
	}
	if _, sensitive := extraSensitiveQueryNames[normalized]; sensitive {
		return true
	}
	return sensitiveNameSuffix(normalized)
}

func sensitiveNameSuffix(normalized string) bool {
	return strings.HasSuffix(normalized, "token") ||
		strings.HasSuffix(normalized, "apikey") ||
		strings.HasSuffix(normalized, "secret") ||
		strings.HasSuffix(normalized, "authorization") ||
		strings.HasSuffix(normalized, "accountid")
}

func normalizeName(name string) string {
	var normalized strings.Builder
	normalized.Grow(len(name))
	for _, character := range name {
		switch character {
		case '-', '_':
			continue
		default:
			normalized.WriteRune(character)
		}
	}
	return strings.ToLower(normalized.String())
}

func isBase64URLByte(value byte) bool {
	return value >= 'a' && value <= 'z' ||
		value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' ||
		value == '_' || value == '-'
}
