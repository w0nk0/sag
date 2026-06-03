package edge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const (
	baseURL            = "api.msedgeservices.com/tts/cognitiveservices"
	trustedClientToken = "6A5AA1D4EAFF4E9FB37E23D68491D6F4"
	websocketURL       = "wss://" + baseURL + "/websocket/v1?Ocp-Apim-Subscription-Key=" + trustedClientToken
	voiceListURL       = "https://" + baseURL + "/voices/list?Ocp-Apim-Subscription-Key=" + trustedClientToken
	chromiumVersion    = "140.0.3485.14"
	chromiumMajor      = "140"
	secMSGECVersion    = "1-" + chromiumVersion
	winEpochSeconds    = 11644473600
)

const DefaultVoice = "en-US-EmmaMultilingualNeural"

var (
	voicePattern = regexp.MustCompile(`^([a-z]{2,})-([A-Z]{2,})-(.+Neural)$`)
	ratePattern  = regexp.MustCompile(`^[+-]\d+%$`)
	pitchPattern = regexp.MustCompile(`^[+-]\d+Hz$`)
	clockSkewMu  sync.RWMutex
	clockSkewSec float64
)

type Voice struct {
	Name           string `json:"Name"`
	ShortName      string `json:"ShortName"`
	Gender         string `json:"Gender"`
	Locale         string `json:"Locale"`
	SuggestedCodec string `json:"SuggestedCodec"`
	FriendlyName   string `json:"FriendlyName"`
	Status         string `json:"Status"`
}

type Request struct {
	Text   string
	Voice  string
	Rate   string
	Volume string
	Pitch  string
}

func ListVoices(ctx context.Context) ([]Voice, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, voiceListURL+"&Sec-MS-GEC="+generateSecMSGEC()+"&Sec-MS-GEC-Version="+secMSGECVersion, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range voiceHeaders() {
		req.Header.Set(k, v)
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusForbidden {
		adjustClockSkew(resp)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, voiceListURL+"&Sec-MS-GEC="+generateSecMSGEC()+"&Sec-MS-GEC-Version="+secMSGECVersion, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range voiceHeaders() {
			req.Header.Set(k, v)
		}
		resp, err = client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
	}
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("edge voice list failed: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var voices []Voice
	if err := json.NewDecoder(resp.Body).Decode(&voices); err != nil {
		return nil, err
	}
	return voices, nil
}

func StreamTTS(ctx context.Context, req Request) (io.ReadCloser, error) {
	text, cfg, parts, err := prepareRequest(req)
	if err != nil {
		return nil, err
	}
	if text == "" {
		return nil, fmt.Errorf("text was empty")
	}

	pr, pw := io.Pipe()
	go func() {
		defer func() {
			_ = pw.Close()
		}()
		for _, part := range parts {
			if err := streamPart(ctx, cfg, part, pw); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
	}()
	return pr, nil
}

func ConvertTTS(ctx context.Context, req Request) ([]byte, error) {
	cfgText, cfg, parts, err := prepareRequest(req)
	if err != nil {
		return nil, err
	}
	if cfgText == "" {
		return nil, fmt.Errorf("text was empty")
	}
	var buf bytes.Buffer
	for _, part := range parts {
		if err := streamPart(ctx, cfg, part, &buf); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

type synthConfig struct {
	Voice  string
	Rate   string
	Volume string
	Pitch  string
}

func prepareRequest(req Request) (string, synthConfig, [][]byte, error) {
	text := strings.TrimSpace(removeIncompatibleCharacters(req.Text))
	cfg := synthConfig{
		Voice:  strings.TrimSpace(req.Voice),
		Rate:   strings.TrimSpace(req.Rate),
		Volume: strings.TrimSpace(req.Volume),
		Pitch:  strings.TrimSpace(req.Pitch),
	}
	if cfg.Voice == "" {
		cfg.Voice = DefaultVoice
	}
	if cfg.Rate == "" {
		cfg.Rate = "+0%"
	}
	if cfg.Volume == "" {
		cfg.Volume = "+0%"
	}
	if cfg.Pitch == "" {
		cfg.Pitch = "+0Hz"
	}
	normalizedVoice, err := normalizeVoice(cfg.Voice)
	if err != nil {
		return "", synthConfig{}, nil, err
	}
	cfg.Voice = normalizedVoice
	if !ratePattern.MatchString(cfg.Rate) {
		return "", synthConfig{}, nil, fmt.Errorf("invalid edge rate %q", cfg.Rate)
	}
	if !ratePattern.MatchString(cfg.Volume) {
		return "", synthConfig{}, nil, fmt.Errorf("invalid edge volume %q", cfg.Volume)
	}
	if !pitchPattern.MatchString(cfg.Pitch) {
		return "", synthConfig{}, nil, fmt.Errorf("invalid edge pitch %q", cfg.Pitch)
	}
	escaped := escapeXML(text)
	parts := splitTextByByteLength(escaped, calcMaxMessageSize(cfg))
	return text, cfg, parts, nil
}

func streamPart(ctx context.Context, cfg synthConfig, text []byte, dst io.Writer) error {
	conn, err := dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(speechConfigMessage())); err != nil {
		return err
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(ssmlMessage(connectID(), dateToString(), mkSSML(cfg, string(text))))); err != nil {
		return err
	}

	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}

		switch messageType {
		case websocket.TextMessage:
			headers, _ := processWebsocketMessage(data)
			switch headers["Path"] {
			case "turn.end":
				return nil
			case "response", "turn.start", "audio.metadata":
				continue
			default:
				return fmt.Errorf("edge websocket returned unknown text path %q", headers["Path"])
			}
		case websocket.BinaryMessage:
			if len(data) < 2 {
				return fmt.Errorf("edge websocket returned short binary message")
			}
			headerLength := int(binary.BigEndian.Uint16(data[:2]))
			if headerLength+2 > len(data) {
				return fmt.Errorf("edge websocket returned invalid binary header length")
			}
			headers := parseBinaryHeaders(data[2 : 2+headerLength])
			if headers["Path"] != "audio" {
				return fmt.Errorf("edge websocket binary path was %q", headers["Path"])
			}
			audioData := data[headerLength+2:]
			contentType := headers["Content-Type"]
			if contentType == "" {
				if len(audioData) == 0 {
					continue
				}
				return fmt.Errorf("edge websocket sent binary data without content type")
			}
			if contentType != "audio/mpeg" {
				return fmt.Errorf("edge websocket returned unexpected content type %q", contentType)
			}
			if len(audioData) == 0 {
				return fmt.Errorf("edge websocket returned empty audio chunk")
			}
			if _, err := dst.Write(audioData); err != nil {
				return err
			}
		default:
			return fmt.Errorf("edge websocket returned unexpected message type %d", messageType)
		}
	}
}

func dial(ctx context.Context) (*websocket.Conn, error) {
	u, err := url.Parse(websocketURL + "&Sec-MS-GEC=" + generateSecMSGEC() + "&Sec-MS-GEC-Version=" + secMSGECVersion + "&ConnectionId=" + connectID())
	if err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{
		Proxy:             http.ProxyFromEnvironment,
		EnableCompression: true,
	}
	header := http.Header{}
	for k, v := range websocketHeaders() {
		header.Set(k, v)
	}

	conn, resp, err := dialer.DialContext(ctx, u.String(), header)
	if err == nil {
		conn.EnableWriteCompression(true)
		return conn, nil
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		return nil, err
	}
	adjustClockSkew(resp)

	u, err = url.Parse(websocketURL + "&Sec-MS-GEC=" + generateSecMSGEC() + "&Sec-MS-GEC-Version=" + secMSGECVersion + "&ConnectionId=" + connectID())
	if err != nil {
		return nil, err
	}
	conn, _, err = dialer.DialContext(ctx, u.String(), header)
	if err != nil {
		return nil, err
	}
	conn.EnableWriteCompression(true)
	return conn, nil
}

func normalizeVoice(voice string) (string, error) {
	if match := voicePattern.FindStringSubmatch(voice); match != nil {
		lang := match[1]
		region := match[2]
		name := match[3]
		if idx := strings.Index(name, "-"); idx >= 0 {
			region = region + "-" + name[:idx]
			name = name[idx+1:]
		}
		voice = fmt.Sprintf("Microsoft Server Speech Text to Speech Voice (%s-%s, %s)", lang, region, name)
	}
	if !strings.HasPrefix(voice, "Microsoft Server Speech Text to Speech Voice (") || !strings.HasSuffix(voice, ")") {
		return "", fmt.Errorf("invalid edge voice %q", voice)
	}
	return voice, nil
}

func voiceHeaders() map[string]string {
	return map[string]string{
		"Authority":        "speech.platform.bing.com",
		"Sec-CH-UA":        "\" Not;A Brand\";v=\"99\", \"Microsoft Edge\";v=\"" + chromiumMajor + "\", \"Chromium\";v=\"" + chromiumMajor + "\"",
		"Sec-CH-UA-Mobile": "?0",
		"Accept":           "*/*",
		"Sec-Fetch-Site":   "none",
		"Sec-Fetch-Mode":   "cors",
		"Sec-Fetch-Dest":   "empty",
		"User-Agent":       userAgent(),
		"Accept-Encoding":  "gzip, deflate, br",
		"Accept-Language":  "en-US,en;q=0.9",
	}
}

func websocketHeaders() map[string]string {
	return map[string]string{
		"Pragma":                 "no-cache",
		"Cache-Control":          "no-cache",
		"Origin":                 "chrome-extension://jdiccldimpdaibmpdkjnbmckianbfold",
		"Sec-WebSocket-Protocol": "synthesize",
		"User-Agent":             userAgent(),
		"Accept-Encoding":        "gzip, deflate, br",
		"Accept-Language":        "en-US,en;q=0.9",
	}
}

func userAgent() string {
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36" +
		" (KHTML, like Gecko) Chrome/" + chromiumMajor + ".0.0.0 Safari/537.36" +
		" Edg/" + chromiumMajor + ".0.0.0"
}

func speechConfigMessage() string {
	return fmt.Sprintf(
		"X-Timestamp:%s\r\nContent-Type:application/json; charset=utf-8\r\nPath:speech.config\r\n\r\n"+
			`{"context":{"synthesis":{"audio":{"metadataoptions":{"sentenceBoundaryEnabled":"false","wordBoundaryEnabled":"true"},"outputFormat":"audio-24khz-48kbitrate-mono-mp3"}}}}`,
		dateToString(),
	)
}

func ssmlMessage(requestID, timestamp, ssml string) string {
	return fmt.Sprintf(
		"X-RequestId:%s\r\nContent-Type:application/ssml+xml\r\nX-Timestamp:%sZ\r\nPath:ssml\r\n\r\n%s",
		requestID, timestamp, ssml,
	)
}

func mkSSML(cfg synthConfig, text string) string {
	return fmt.Sprintf(
		"<speak version='1.0' xmlns='http://www.w3.org/2001/10/synthesis' xml:lang='en-US'><voice name='%s'><prosody pitch='%s' rate='%s' volume='%s'>%s</prosody></voice></speak>",
		cfg.Voice, cfg.Pitch, cfg.Rate, cfg.Volume, text,
	)
}

func calcMaxMessageSize(cfg synthConfig) int {
	const websocketMaxSize = 1 << 16
	overhead := len(ssmlMessage(connectID(), dateToString(), mkSSML(cfg, ""))) + 50
	return websocketMaxSize - overhead
}

func splitTextByByteLength(text string, byteLength int) [][]byte {
	textBytes := []byte(text)
	result := make([][]byte, 0, 1)
	for len(textBytes) > byteLength {
		splitAt := bytes.LastIndex(textBytes[:byteLength], []byte(" "))
		if splitAt == -1 {
			splitAt = byteLength
		}
		for bytes.Contains(textBytes[:splitAt], []byte("&")) {
			ampIndex := bytes.LastIndex(textBytes[:splitAt], []byte("&"))
			if bytes.Index(textBytes[ampIndex:splitAt], []byte(";")) != -1 {
				break
			}
			splitAt = ampIndex - 1
			if splitAt <= 0 {
				break
			}
		}
		chunk := bytes.TrimSpace(textBytes[:splitAt])
		if len(chunk) > 0 {
			result = append(result, chunk)
		}
		if splitAt == 0 {
			splitAt = 1
		}
		textBytes = textBytes[splitAt:]
	}
	finalChunk := bytes.TrimSpace(textBytes)
	if len(finalChunk) > 0 {
		result = append(result, finalChunk)
	}
	return result
}

func processWebsocketMessage(data []byte) (map[string]string, []byte) {
	headers := make(map[string]string)
	headerEnd := bytes.Index(data, []byte("\r\n\r\n"))
	if headerEnd == -1 {
		return headers, data
	}
	for _, line := range bytes.Split(data[:headerEnd], []byte("\r\n")) {
		if len(line) == 0 {
			continue
		}
		parts := bytes.SplitN(line, []byte(":"), 2)
		if len(parts) != 2 {
			continue
		}
		headers[string(bytes.TrimSpace(parts[0]))] = string(bytes.TrimSpace(parts[1]))
	}
	return headers, data[headerEnd+4:]
}

func parseBinaryHeaders(data []byte) map[string]string {
	headers := make(map[string]string)
	for _, line := range bytes.Split(data, []byte("\r\n")) {
		if len(line) == 0 {
			continue
		}
		parts := bytes.SplitN(line, []byte(":"), 2)
		if len(parts) != 2 {
			continue
		}
		headers[string(parts[0])] = string(bytes.TrimSpace(parts[1]))
	}
	return headers
}

func connectID() string {
	return strings.ReplaceAll(uuid.New().String(), "-", "")
}

func dateToString() string {
	return time.Now().UTC().Format("Mon Jan 02 2006 15:04:05 GMT+0000 (Coordinated Universal Time)")
}

func removeIncompatibleCharacters(s string) string {
	var b strings.Builder
	for _, r := range s {
		code := int(r)
		if (0 <= code && code <= 8) || (11 <= code && code <= 12) || (14 <= code && code <= 31) {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func escapeXML(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			if unicode.IsPrint(r) || unicode.IsSpace(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func generateSecMSGEC() string {
	ticks := currentUnixTimestamp() + winEpochSeconds
	ticks = math.Floor(ticks/300) * 300
	ticks *= 1e9 / 100
	hash := sha256.Sum256([]byte(fmt.Sprintf("%.0f%s", ticks, trustedClientToken)))
	return fmt.Sprintf("%X", hash)
}

func currentUnixTimestamp() float64 {
	clockSkewMu.RLock()
	defer clockSkewMu.RUnlock()
	return float64(time.Now().UTC().Unix()) + clockSkewSec
}

func adjustClockSkew(resp *http.Response) {
	if resp == nil {
		return
	}
	dateHeader := resp.Header.Get("Date")
	if dateHeader == "" {
		return
	}
	serverTime, err := time.Parse(time.RFC1123, dateHeader)
	if err != nil {
		return
	}
	clockSkewMu.Lock()
	defer clockSkewMu.Unlock()
	clockSkewSec += float64(serverTime.UTC().Unix()) - (float64(time.Now().UTC().Unix()) + clockSkewSec)
}
