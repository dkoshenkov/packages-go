package httpx

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dkoshenkov/packages-go/logx"
	"github.com/dkoshenkov/packages-go/middlewarex"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// Response describes typed HTTP response envelope.
type Response[T any] struct {
	Status  int
	Body    *T
	Headers http.Header
	Cookies []*http.Cookie
}

// OK returns 200 response with JSON body.
func OK[T any](body T) Response[T] {
	return WithStatus(http.StatusOK, body)
}

// Created returns 201 response with JSON body.
func Created[T any](body T) Response[T] {
	return WithStatus(http.StatusCreated, body)
}

// NoContent returns 204 response without body.
func NoContent() Response[struct{}] {
	return Response[struct{}]{Status: http.StatusNoContent}
}

// Status returns custom status without body.
func Status(code int) Response[struct{}] {
	return Response[struct{}]{Status: code}
}

// WithStatus returns response with custom status and JSON body.
func WithStatus[T any](code int, body T) Response[T] {
	return Response[T]{
		Status: code,
		Body:   &body,
	}
}

// DecodeFunc decodes HTTP request into typed payload.
type DecodeFunc[Req any] func(*http.Request) (Req, error)

// EncodeFunc encodes typed response into HTTP response.
type EncodeFunc[Resp any] func(http.ResponseWriter, *http.Request, Response[Resp]) error

// Option customizes typed JSON adapter behavior.
type Option[Req, Resp any] interface {
	optionMarker
}

type decoderOption[Req, Resp any] struct {
	fn DecodeFunc[Req]
}

func (decoderOption[Req, Resp]) option() {}

type encoderOption[Req, Resp any] struct {
	fn EncodeFunc[Resp]
}

func (encoderOption[Req, Resp]) option() {}

type middlewaresOption[Req, Resp any] struct {
	middlewares []middlewarex.Middleware[Req, Response[Resp]]
}

func (middlewaresOption[Req, Resp]) option() {}

type runtimeOption[Req, Resp any] struct {
	runtime Runtime
}

func (runtimeOption[Req, Resp]) option() {}

type jsonConfig[Req, Resp any] struct {
	decoder      DecodeFunc[Req]
	encoder      EncodeFunc[Resp]
	middlewares  []middlewarex.Middleware[Req, Response[Resp]]
	runtime      *Runtime
	statusMapper StatusMapper
	errorEncoder ErrorEncoder

	statusMapperWasSet bool
	errorEncoderWasSet bool
}

// WithDecoder sets request decoder for JSON adapter.
func WithDecoder[Req, Resp any](fn DecodeFunc[Req]) Option[Req, Resp] {
	return decoderOption[Req, Resp]{fn: fn}
}

// WithEncoder sets response encoder for JSON adapter.
func WithEncoder[Req, Resp any](fn EncodeFunc[Resp]) Option[Req, Resp] {
	return encoderOption[Req, Resp]{fn: fn}
}

// WithMiddlewares applies typed middleware chain before handler execution.
func WithMiddlewares[Req, Resp any](mw ...middlewarex.Middleware[Req, Response[Resp]]) Option[Req, Resp] {
	return middlewaresOption[Req, Resp]{middlewares: mw}
}

// WithRuntime sets shared runtime defaults for JSON adapter.
func WithRuntime[Req, Resp any](runtime Runtime) Option[Req, Resp] {
	return runtimeOption[Req, Resp]{runtime: runtime}
}

// DecodeJSON decodes JSON body into request value.
func DecodeJSON[Req any](r *http.Request) (Req, error) {
	return decodeJSON[Req](r, DecodeOptions{AllowEmptyBody: true})
}

// DecodeOptions configures JSON request decoding. The zero value rejects an
// empty body and otherwise retains encoding/json's default field handling.
type DecodeOptions struct {
	RequireObject         bool
	AllowEmptyBody        bool
	DisallowUnknownFields bool
}

// JSONDecoder returns a request decoder configured with options. DecodeJSON
// remains unchanged for callers that need its legacy empty-body behavior.
func JSONDecoder[Req any](opts DecodeOptions) DecodeFunc[Req] {
	return func(r *http.Request) (Req, error) {
		return decodeJSON[Req](r, opts)
	}
}

func decodeJSON[Req any](r *http.Request, opts DecodeOptions) (Req, error) {
	var req Req
	body, err := requestJSONReader(r, opts)
	if err != nil || body == nil {
		return req, err
	}
	if err := decodeRequestJSON(body, &req, opts); err != nil {
		return req, classifyJSONReadError(err)
	}
	return req, nil
}

// DecodeBorrowedRawJSON validates a single request JSON value and calls consume
// with its original bytes. The bytes may only be read during consume. Copy
// them before retaining any part. The callback's error is returned unchanged.
// An allowed empty body is passed to consume as nil. Consume must be non-nil.
func (opts DecodeOptions) DecodeBorrowedRawJSON(r *http.Request, consume func([]byte) error) error {
	body, err := requestJSONReader(r, opts)
	if err != nil {
		return err
	}
	if body == nil {
		return consume(nil)
	}
	var consumeErr error
	if err := decodeBorrowedRawJSON(body, opts, func(data []byte) {
		consumeErr = consume(data)
	}); err != nil {
		return classifyJSONReadError(err)
	}
	return consumeErr
}

func requestJSONReader(r *http.Request, opts DecodeOptions) (*bufio.Reader, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		if opts.AllowEmptyBody {
			return nil, nil
		}
		return nil, middlewarex.BadRequest(io.EOF)
	}

	body := bufio.NewReader(r.Body)
	_, err := body.Peek(1)
	if errors.Is(err, io.EOF) {
		if opts.AllowEmptyBody {
			return nil, nil
		}
		return nil, middlewarex.BadRequest(err)
	}
	if err != nil {
		return nil, classifyJSONReadError(err)
	}
	if opts.RequireObject {
		first, err := firstJSONByte(body)
		if err != nil {
			return nil, classifyJSONReadError(err)
		}
		if first != '{' {
			return nil, middlewarex.BadRequest(errJSONBodyMustBeObject)
		}
	}
	return body, nil
}

func decodeLegacyJSON(body io.Reader, dst any, opts DecodeOptions) error {
	decoder := json.NewDecoder(body)
	if opts.DisallowUnknownFields {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	switch err := decoder.Decode(new(struct{})); err {
	case io.EOF:
		return nil
	case nil:
		return errJSONSingleValue
	default:
		return err
	}
}

func firstJSONByte(body *bufio.Reader) (byte, error) {
	for {
		b, err := body.ReadByte()
		if err != nil {
			return 0, err
		}
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			continue
		}
		if err := body.UnreadByte(); err != nil {
			return 0, err
		}
		return b, nil
	}
}

func classifyJSONReadError(err error) error {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return middlewarex.PayloadTooLarge(err)
	}
	return middlewarex.BadRequest(err)
}

// EncodeJSON encodes typed response as JSON.
func EncodeJSON[T any](w http.ResponseWriter, _ *http.Request, resp Response[T]) error {
	status := responseStatus(resp.Status, resp.Body)
	for name, values := range resp.Headers {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	for _, cookie := range resp.Cookies {
		if cookie != nil {
			http.SetCookie(w, cookie)
		}
	}
	if resp.Body == nil {
		w.WriteHeader(status)
		return nil
	}

	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(resp.Body)
}

// JSON adapts typed middlewarex handler to http.Handler.
func JSON[Req, Resp any](handler middlewarex.Handler[Req, Response[Resp]], opts ...Option[Req, Resp]) http.Handler {
	cfg := jsonConfig[Req, Resp]{
		decoder: DecodeJSON[Req],
		encoder: EncodeJSON[Resp],
	}

	for _, opt := range opts {
		switch opt := opt.(type) {
		case nil:
			continue
		case decoderOption[Req, Resp]:
			cfg.decoder = opt.fn
		case encoderOption[Req, Resp]:
			cfg.encoder = opt.fn
		case middlewaresOption[Req, Resp]:
			cfg.middlewares = append(cfg.middlewares, opt.middlewares...)
		case runtimeOption[Req, Resp]:
			runtime := opt.runtime
			cfg.runtime = &runtime
		case statusMapperOption:
			cfg.statusMapper = opt.statusMapper
			cfg.statusMapperWasSet = true
		case errorEncoderOption:
			cfg.errorEncoder = opt.errorEncoder
			cfg.errorEncoderWasSet = true
		}
	}

	runtime := runtimeOrDefault(cfg.runtime)
	if cfg.statusMapper == nil {
		cfg.statusMapper = runtime.StatusMapper
	}
	if cfg.errorEncoder == nil {
		if cfg.runtime != nil && cfg.runtime.ErrorEncoder != nil && !cfg.statusMapperWasSet && !cfg.errorEncoderWasSet {
			cfg.errorEncoder = runtime.ErrorEncoder
		} else {
			cfg.errorEncoder = DefaultErrorEncoder(cfg.statusMapper)
		}
	}
	runtime.StatusMapper = cfg.statusMapper
	runtime.ErrorEncoder = cfg.errorEncoder

	middleware := runtimeMiddlewares[Req, Resp](runtime)
	middleware = append(middleware, cfg.middlewares...)
	wrapped := middlewarex.Chain(handler, middleware...)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writer := &trackingResponseWriter{ResponseWriter: w}
		r = runtime.prepareRequest(writer, r)
		startedAt := time.Now()
		handleError := func(err error, onlyIfUnwritten bool) {
			if runtime.logRequests {
				logRequestFinish(runtime.Logger, r, startedAt, cfg.statusMapper.Status(err), err)
			}
			if !onlyIfUnwritten || !writer.Written() {
				WriteError(writer, r, err, statusMapperOption{statusMapper: cfg.statusMapper}, errorEncoderOption{errorEncoder: cfg.errorEncoder})
			}
		}
		if runtime.logRequests {
			logRequestStart(runtime.Logger, r)
		}

		req, err := cfg.decoder(r)
		if err != nil {
			handleError(err, false)
			return
		}

		resp, err := wrapped(r.Context(), req)
		if err != nil {
			handleError(err, false)
			return
		}
		if err := cfg.encoder(writer, r, resp); err != nil {
			handleError(err, true)
			return
		}
		if runtime.logRequests {
			logRequestFinish(runtime.Logger, r, startedAt, responseStatus(resp.Status, resp.Body), nil)
		}
	})
}

func responseStatus[T any](status int, body *T) int {
	if status > 0 {
		return status
	}
	if body == nil {
		return http.StatusNoContent
	}
	return http.StatusOK
}

type trackingResponseWriter struct {
	http.ResponseWriter
	written bool
}

func (w *trackingResponseWriter) WriteHeader(statusCode int) {
	w.written = true
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *trackingResponseWriter) Write(p []byte) (int, error) {
	w.written = true
	return w.ResponseWriter.Write(p)
}

func (w *trackingResponseWriter) Written() bool {
	if w == nil {
		return false
	}
	return w.written
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (w *trackingResponseWriter) Unwrap() http.ResponseWriter {
	if w == nil {
		return nil
	}
	return w.ResponseWriter
}

func runtimeOrDefault(runtime *Runtime) Runtime {
	if runtime == nil {
		return NewRuntime()
	}

	result := *runtime
	if result.StatusMapper == nil {
		result.StatusMapper = StatusMapperFunc(DefaultStatusMapper)
	}
	if strings.TrimSpace(result.requestIDHeader) == "" {
		result.requestIDHeader = defaultRequestIDHeader
	}
	if result.timeout == 0 {
		result.timeout = defaultTimeout
	}
	if result.ErrorEncoder == nil {
		result.ErrorEncoder = DefaultErrorEncoder(result.StatusMapper)
	}
	if !result.logRequestsWasSet {
		result.logRequests = true
	}
	return result
}

func (rt Runtime) prepareRequest(w http.ResponseWriter, r *http.Request) *http.Request {
	headerName := strings.TrimSpace(rt.requestIDHeader)
	if headerName == "" {
		headerName = defaultRequestIDHeader
	}

	requestID := strings.TrimSpace(r.Header.Get(headerName))
	if requestID == "" {
		requestID = uuid.NewString()
	}

	w.Header().Set(headerName, requestID)
	ctx := middlewarex.WithRequestID(r.Context(), requestID)
	if rt.contextLoggerSet {
		ctx = logx.WithContext(ctx, rt.contextLogger)
	}
	return r.WithContext(ctx)
}

func runtimeMiddlewares[Req, Resp any](rt Runtime) []middlewarex.Middleware[Req, Response[Resp]] {
	var result []middlewarex.Middleware[Req, Response[Resp]]
	if rt.Logger != nil {
		result = append(result, middlewarex.Recovery[Req, Response[Resp]](rt.Logger))
	} else if rt.contextLoggerSet {
		result = append(result, middlewarex.RecoveryContext[Req, Response[Resp]]())
	}
	if rt.timeout > 0 {
		result = append(result, middlewarex.Timeout[Req, Response[Resp]](rt.timeout))
	}
	return result
}

func requestContextLogger(ctx context.Context) *zerolog.Logger {
	logger := zerolog.Ctx(ctx)
	if logger == nil || logger.GetLevel() == zerolog.Disabled {
		return nil
	}
	return logger
}

func logRequestStart(logger middlewarex.Logger, r *http.Request) {
	if r == nil {
		return
	}
	ctx := r.Context()
	var contextLogger *zerolog.Logger
	if logger == nil {
		contextLogger = requestContextLogger(ctx)
		if contextLogger == nil {
			return
		}
	}
	event := middlewarex.Event{
		Level:   "info",
		Name:    "http",
		Message: "request started",
		Fields: map[string]any{
			"method": r.Method,
			"path":   r.URL.Path,
		},
	}
	if logger != nil {
		logger.Log(ctx, event)
		return
	}
	logContextEvent(ctx, contextLogger, event)
}

func logRequestFinish(logger middlewarex.Logger, r *http.Request, startedAt time.Time, status int, err error) {
	if r == nil {
		return
	}
	ctx := r.Context()
	var contextLogger *zerolog.Logger
	if logger == nil {
		contextLogger = requestContextLogger(ctx)
		if contextLogger == nil {
			return
		}
	}

	level := "info"
	if err != nil {
		level = "error"
	}
	event := middlewarex.Event{
		Level:    level,
		Name:     "http",
		Message:  "request finished",
		Duration: time.Since(startedAt),
		Err:      err,
		Fields: map[string]any{
			"method": r.Method,
			"path":   r.URL.Path,
			"status": status,
		},
	}
	if logger != nil {
		logger.Log(ctx, event)
		return
	}
	logContextEvent(ctx, contextLogger, event)
}

func logContextEvent(ctx context.Context, logger *zerolog.Logger, event middlewarex.Event) {
	entry := logger.WithLevel(parseLogLevel(event.Level)).
		Str("name", event.Name).
		Dur("duration", event.Duration)
	if event.RequestID != "" {
		entry = entry.Str("request_id", event.RequestID)
	} else if requestID, ok := middlewarex.RequestIDFromContext(ctx); ok && requestID != "" {
		entry = entry.Str("request_id", requestID)
	}
	if event.Subject != "" {
		entry = entry.Str("subject", event.Subject)
	} else if identity, ok := middlewarex.IdentityFromContext(ctx); ok && identity.Subject != "" {
		entry = entry.Str("subject", identity.Subject)
	}
	for key, value := range event.Fields {
		entry = entry.Interface(key, value)
	}
	if event.Err != nil {
		entry = entry.Err(event.Err)
	}
	entry.Msg(event.Message)
}

func parseLogLevel(level string) zerolog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "trace":
		return zerolog.TraceLevel
	case "debug":
		return zerolog.DebugLevel
	case "warn", "warning":
		return zerolog.WarnLevel
	case "error":
		return zerolog.ErrorLevel
	case "fatal":
		return zerolog.FatalLevel
	case "panic":
		return zerolog.PanicLevel
	default:
		return zerolog.InfoLevel
	}
}
