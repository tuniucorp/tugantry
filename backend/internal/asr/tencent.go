package asr

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	tencentHost = "asr.cloud.tencent.com"
	tencentPath = "/asr/v2"
)

type Result struct {
	Text     string
	FullText string
	Final    bool
}

type Session interface {
	WritePCM([]byte) (Result, error)
	Finish() (Result, error)
	Close() error
}

type Provider interface {
	Start(context.Context, int) (Session, error)
}

type TencentConfig struct {
	AppID           string
	SecretID        string
	SecretKey       string
	EngineModelType string
	Timeout         time.Duration
}

type Tencent struct {
	cfg    TencentConfig
	dialer *websocket.Dialer
	now    func() time.Time
}

func NewTencent(cfg TencentConfig) *Tencent {
	return &Tencent{cfg: cfg, dialer: websocket.DefaultDialer, now: time.Now}
}

func (t *Tencent) Start(ctx context.Context, inputSampleRate int) (Session, error) {
	if inputSampleRate < 8000 || inputSampleRate > 96000 {
		return nil, fmt.Errorf("unsupported input sample rate %d", inputSampleRate)
	}
	endpoint := t.signedURL("", t.now())
	conn, response, err := t.dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		if response != nil {
			if response.Body != nil {
				_ = response.Body.Close()
			}
			return nil, fmt.Errorf("connect Tencent ASR: HTTP %d", response.StatusCode)
		}
		return nil, errors.New("connect Tencent ASR failed")
	}
	_ = conn.SetReadDeadline(time.Now().Add(t.cfg.Timeout))
	_, message, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read Tencent ASR handshake: %w", err)
	}
	var handshake tencentMessage
	if err = json.Unmarshal(message, &handshake); err != nil || handshake.Code != 0 {
		_ = conn.Close()
		if err != nil {
			return nil, errors.New("invalid Tencent ASR handshake")
		}
		return nil, fmt.Errorf("Tencent ASR handshake failed: %s", safeProviderMessage(handshake.Message))
	}
	_ = conn.SetReadDeadline(time.Time{})
	session := &tencentSession{
		conn:            conn,
		inputSampleRate: inputSampleRate,
		timeout:         t.cfg.Timeout,
		events:          make(chan Result, 16),
		final:           make(chan struct{}),
	}
	go session.receive()
	return session, nil
}

func (t *Tencent) signedURL(voiceID string, now time.Time) string {
	if voiceID == "" {
		voiceID = fmt.Sprintf("%d-%d", now.UnixNano(), rand.Uint64())
	}
	params := url.Values{
		"engine_model_type": {t.cfg.EngineModelType},
		"expired":           {strconv.FormatInt(now.Add(24*time.Hour).Unix(), 10)},
		"filter_punc":       {"0"},
		"needvad":           {"1"},
		"nonce":             {strconv.FormatUint(rand.Uint64N(9_999_999_999)+1, 10)},
		"secretid":          {t.cfg.SecretID},
		"timestamp":         {strconv.FormatInt(now.Unix(), 10)},
		"voice_format":      {"1"},
		"voice_id":          {voiceID},
		"word_info":         {"0"},
	}
	signText := tencentHost + tencentPath + "/" + t.cfg.AppID + "?" + params.Encode()
	mac := hmac.New(sha1.New, []byte(t.cfg.SecretKey))
	_, _ = mac.Write([]byte(signText))
	params.Set("signature", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return "wss://" + tencentHost + tencentPath + "/" + t.cfg.AppID + "?" + params.Encode()
}

type tencentSession struct {
	conn            *websocket.Conn
	inputSampleRate int
	timeout         time.Duration
	writeMu         sync.Mutex
	stateMu         sync.Mutex
	sentences       map[int]string
	fullText        string
	lastErr         error
	events          chan Result
	final           chan struct{}
	finalOnce       sync.Once
	closeOnce       sync.Once
}

type tencentMessage struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Final   int            `json:"final"`
	Result  *tencentResult `json:"result"`
}

type tencentResult struct {
	Index        int    `json:"index"`
	SliceType    int    `json:"slice_type"`
	VoiceTextStr string `json:"voice_text_str"`
}

func (s *tencentSession) WritePCM(pcmF32LE []byte) (Result, error) {
	s.stateMu.Lock()
	lastErr := s.lastErr
	s.stateMu.Unlock()
	if lastErr != nil {
		return Result{}, lastErr
	}
	audio, err := pcmF32ToS16LE(pcmF32LE, s.inputSampleRate, 16000)
	if err != nil {
		return Result{}, err
	}
	if len(audio) > 0 {
		s.writeMu.Lock()
		err = s.conn.WriteMessage(websocket.BinaryMessage, audio)
		s.writeMu.Unlock()
		if err != nil {
			return Result{}, fmt.Errorf("send audio to Tencent ASR: %w", err)
		}
	}
	return s.latest(), nil
}

func (s *tencentSession) Finish() (Result, error) {
	s.writeMu.Lock()
	err := s.conn.WriteJSON(map[string]string{"type": "end"})
	s.writeMu.Unlock()
	if err != nil {
		_ = s.Close()
		return Result{}, fmt.Errorf("finish Tencent ASR: %w", err)
	}
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case <-s.final:
	case <-timer.C:
		_ = s.Close()
		return Result{}, errors.New("Tencent ASR final result timed out")
	}
	result := s.latest()
	s.stateMu.Lock()
	result.FullText = s.fullText
	err = s.lastErr
	s.stateMu.Unlock()
	result.Final = true
	_ = s.Close()
	return result, err
}

func (s *tencentSession) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.writeMu.Lock()
		err = s.conn.Close()
		s.writeMu.Unlock()
		s.signalFinal()
	})
	return err
}

func (s *tencentSession) receive() {
	defer s.signalFinal()
	for {
		_, raw, err := s.conn.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				s.setError(errors.New("Tencent ASR connection closed"))
			}
			return
		}
		var message tencentMessage
		if json.Unmarshal(raw, &message) != nil {
			s.setError(errors.New("Tencent ASR returned an invalid response"))
			return
		}
		if message.Code != 0 {
			s.setError(fmt.Errorf("Tencent ASR failed: %s", safeProviderMessage(message.Message)))
			return
		}
		if message.Result != nil {
			s.addResult(*message.Result)
		}
		if message.Final == 1 {
			return
		}
	}
}

func (s *tencentSession) addResult(result tencentResult) {
	text := strings.TrimSpace(result.VoiceTextStr)
	if text == "" {
		return
	}
	s.stateMu.Lock()
	if s.sentences == nil {
		s.sentences = map[int]string{}
	}
	previous := s.fullText
	s.sentences[result.Index] = text
	var builder strings.Builder
	for index := 0; ; index++ {
		value, ok := s.sentences[index]
		if !ok {
			break
		}
		builder.WriteString(value)
	}
	merged := builder.String()
	if merged == "" {
		merged = text
	}
	s.fullText = merged
	delta := text
	if strings.HasPrefix(merged, previous) {
		delta = strings.TrimSpace(strings.TrimPrefix(merged, previous))
	}
	event := Result{Text: delta, FullText: merged, Final: result.SliceType == 2}
	s.stateMu.Unlock()
	select {
	case s.events <- event:
	default:
		select {
		case <-s.events:
		default:
		}
		s.events <- event
	}
}

func (s *tencentSession) latest() Result {
	result := Result{}
	for {
		select {
		case result = <-s.events:
		default:
			if result.FullText == "" {
				s.stateMu.Lock()
				result.FullText = s.fullText
				s.stateMu.Unlock()
			}
			return result
		}
	}
}

func (s *tencentSession) setError(err error) {
	s.stateMu.Lock()
	s.lastErr = err
	s.stateMu.Unlock()
}

func (s *tencentSession) signalFinal() {
	s.finalOnce.Do(func() { close(s.final) })
}

func pcmF32ToS16LE(input []byte, inputRate, outputRate int) ([]byte, error) {
	if len(input)%4 != 0 {
		return nil, errors.New("PCM float32 payload is not frame-aligned")
	}
	if len(input) == 0 {
		return nil, nil
	}
	samples := make([]float64, len(input)/4)
	for i := range samples {
		value := math.Float32frombits(binary.LittleEndian.Uint32(input[i*4:]))
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			value = 0
		}
		samples[i] = float64(value)
	}
	outputCount := len(samples)
	if inputRate != outputRate {
		outputCount = max(1, len(samples)*outputRate/inputRate)
	}
	output := make([]byte, outputCount*2)
	for i := range outputCount {
		source := float64(i) * float64(len(samples)-1) / float64(max(1, outputCount-1))
		left := int(source)
		right := min(left+1, len(samples)-1)
		value := samples[left] + (samples[right]-samples[left])*(source-float64(left))
		value = math.Max(-1, math.Min(1, value))
		binary.LittleEndian.PutUint16(output[i*2:], uint16(int16(value*32767)))
	}
	return output, nil
}

func safeProviderMessage(message string) string {
	message = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, message)
	if len(message) > 240 {
		message = message[:240]
	}
	if message == "" {
		return "provider error"
	}
	return message
}
