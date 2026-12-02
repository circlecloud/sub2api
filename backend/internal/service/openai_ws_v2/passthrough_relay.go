package openai_ws_v2

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
)

type FrameConn interface {
	ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error)
	WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error
	Close() error
}

type Usage struct {
	InputTokens              int
	ImageInputTokens         int
	OutputTokens             int
	CacheCreationInputTokens int
	CacheReadInputTokens     int
	ImageOutputTokens        int
	ThinkingTokens           int
}

type RelayResult struct {
	RequestModel          string
	ResponseModel         string
	ResponseModelConflict bool
	// ResponseServiceTier is the raw service_tier declared by the last terminal
	// response event; "" when the upstream never declared one.
	ResponseServiceTier     string
	Usage                   Usage
	RequestID               string
	TerminalEventType       string
	FirstTokenMs            *int
	StreamFirstEventMs      *int
	Duration                time.Duration
	ClientToUpstreamFrames  int64
	UpstreamToClientFrames  int64
	DroppedDownstreamFrames int64
}

type FirstByteSnapshot struct {
	At time.Time
	Ms *int
}

type RelayTurnResult struct {
	TurnIndex             int
	RequestModel          string
	ResponseModel         string
	ResponseModelConflict bool
	ResponseServiceTier   string
	Usage                 Usage
	RequestID             string
	TerminalEventType     string
	StartedAt             time.Time
	Duration              time.Duration
	FirstTokenMs          *int
	FirstByteAt           time.Time
	FirstByteMs           *int
	FirstByteSnapshot     FirstByteSnapshot
	StreamFirstEventMs    *int
}

type RelayExit struct {
	Stage           string
	Err             error
	Graceful        bool
	WroteDownstream bool
}

type RelayOptions struct {
	WriteTimeout                    time.Duration
	IdleTimeout                     time.Duration
	UpstreamDrainTimeout            time.Duration
	FirstTurnStartedAt              time.Time
	TakeNextTurnStartedAt           func() time.Time
	FirstMessageType                coderws.MessageType
	FirstMessageSent                bool
	StartClientAfterFirstDownstream bool
	OnUsageParseFailure             func(eventType string, usageRaw string)
	RelayFirstByteAt                func() time.Time
	CurrentTurnFirstByteAt          func() time.Time
	FirstByteSnapshotForTurn        func(turnIndex int) FirstByteSnapshot
	OnTurnComplete                  func(turn RelayTurnResult)
	BeforeWriteClient               func(msgType coderws.MessageType, payload []byte, wroteDownstream bool) error
	BeforeClientWrite               func(msgType coderws.MessageType, payload []byte)
	AfterClientWrite                func(msgType coderws.MessageType, payload []byte, writeErr error)
	BeforeRelayCancel               func(exit RelayExit)
	// ShouldDrainClientReadError opts selected rejected client frames into the
	// existing bounded upstream drain without changing their error or graceful
	// classification. It runs before BeforeRelayCancel and downstream writes
	// are dropped before that hook can close the client.
	ShouldDrainClientReadError func(error) bool
	// OnUpstreamReadExit runs in the upstream reader before signaling its exit.
	// It captures final diagnostics; it must not wait for the reader to exit.
	OnUpstreamReadExit func(exit RelayExit)
	ReadClientFrame    func(ctx context.Context, clientConn FrameConn) (coderws.MessageType, []byte, error)
	OnTrace            func(event RelayTraceEvent)
	// IsFirstTokenEvent decides which upstream event marks the first token.
	// Nil keeps the built-in delta-based rule.
	IsFirstTokenEvent func(eventType string, message []byte) bool
	// OnTurnStart is called immediately before a response.create frame is
	// written upstream, with the timestamp used as that turn's timing origin.
	// Returning an error aborts the write so the timing tracker cannot be lost.
	OnTurnStart func(turnIndex int, startAt time.Time) error
	// OnFirstByte is called once for the first meaningful response-scoped
	// upstream frame of a turn. Lifecycle and auxiliary frames are excluded.
	OnFirstByte func(turnIndex int, at time.Time)
	Now         func() time.Time
}

type RelayTraceEvent struct {
	Stage           string
	Direction       string
	MessageType     string
	PayloadBytes    int
	Graceful        bool
	WroteDownstream bool
	Error           string
}

type relayState struct {
	turnWroteDownstream      atomic.Bool
	onUpstreamReadExit       func(RelayExit)
	usage                    Usage
	turnUsage                Usage
	requestModelMu           sync.RWMutex
	requestModel             string
	pendingTurnStart         atomic.Pointer[time.Time]
	turnStartUnixNano        atomic.Int64
	lastResponseID           string
	lastResponseModel        string
	lastResponseServiceTier  string
	responseConflict         bool
	terminalEventType        string
	firstTokenMs             *int
	streamFirstEventMs       *int
	relayFirstByteAt         func() time.Time
	currentTurnFirstByteAt   func() time.Time
	firstByteSnapshotForTurn func(turnIndex int) FirstByteSnapshot
	onFirstByte              func(turnIndex int, at time.Time)
	turnTimingByID           map[string]*relayTurnTiming
	completedResponseIDs     map[string]struct{}
	activeResponseID         string
	activeTurn               *relayTurnTiming
	pendingBareError         *observedUpstreamEvent
	pendingTurnIndex         atomic.Int64
	nextTurnIndex            int
	activeTurnIndex          int
	isFirstTokenEvent        func(eventType string, message []byte) bool
	messageFirstByteAt       time.Time
	lastTurnDuration         time.Duration
	hasCompletedTurn         bool
}

type relayExitSignal struct {
	stage           string
	err             error
	graceful        bool
	wroteDownstream bool
}

type observedUpstreamEvent struct {
	terminal            bool
	eventType           string
	responseID          string
	turnIndex           int
	usage               Usage
	startedAt           time.Time
	responseModel       string
	responseConflict    bool
	responseServiceTier string
	duration            time.Duration
	firstToken          *int
	streamFirstEvent    *int
	firstByteAt         time.Time
	firstByteMs         *int
}

type relayTurnTiming struct {
	turnIndex             int
	startAt               time.Time
	firstTokenMs          *int
	streamFirstEventMs    *int
	firstResponseModel    string
	terminalResponseModel string
	responseModelConflict bool
	// terminalResponseServiceTier is only taken from terminal events: earlier
	// events echo the requested tier, not the one the upstream actually used.
	terminalResponseServiceTier string
	firstByteMarked             bool
	firstByteAt                 time.Time
	finishedAt                  time.Time
}

func Relay(
	ctx context.Context,
	clientConn FrameConn,
	upstreamConn FrameConn,
	firstClientMessage []byte,
	options RelayOptions,
) (RelayResult, *RelayExit) {
	result := RelayResult{RequestModel: strings.TrimSpace(gjson.GetBytes(firstClientMessage, "model").String())}
	if clientConn == nil || upstreamConn == nil {
		return result, &RelayExit{Stage: "relay_init", Err: errors.New("relay connection is nil")}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	nowFn := options.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	writeTimeout := options.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = 2 * time.Minute
	}
	drainTimeout := options.UpstreamDrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = 1200 * time.Millisecond
	}
	firstMessageType := options.FirstMessageType
	if firstMessageType != coderws.MessageBinary {
		firstMessageType = coderws.MessageText
	}
	startAt := nowFn()
	firstTurnStartedAt := options.FirstTurnStartedAt
	if firstTurnStartedAt.IsZero() {
		firstTurnStartedAt = startAt
	}
	state := &relayState{
		onUpstreamReadExit:       options.OnUpstreamReadExit,
		requestModel:             result.RequestModel,
		relayFirstByteAt:         options.RelayFirstByteAt,
		currentTurnFirstByteAt:   options.CurrentTurnFirstByteAt,
		firstByteSnapshotForTurn: options.FirstByteSnapshotForTurn,
		onFirstByte:              options.OnFirstByte,
		nextTurnIndex:            1,
		activeTurnIndex:          1,
		isFirstTokenEvent:        options.IsFirstTokenEvent,
	}
	state.turnStartUnixNano.Store(firstTurnStartedAt.UnixNano())
	if isClientResponseCreateFrame(firstMessageType, firstClientMessage) {
		state.setPendingTurnStartedAt(firstTurnStartedAt)
		state.pendingTurnIndex.Store(1)
	}
	onTrace := options.OnTrace

	relayCtx, relayCancel := context.WithCancel(ctx)
	defer relayCancel()
	var closeUpstreamOnce sync.Once
	closeUpstream := func() {
		closeUpstreamOnce.Do(func() {
			_ = upstreamConn.Close()
		})
	}

	lastActivity := atomic.Int64{}
	lastActivity.Store(nowFn().UnixNano())
	markActivity := func() {
		lastActivity.Store(nowFn().UnixNano())
	}

	writeUpstream := func(msgType coderws.MessageType, payload []byte) error {
		writeCtx, cancel := context.WithTimeout(relayCtx, writeTimeout)
		defer cancel()
		return upstreamConn.WriteFrame(writeCtx, msgType, payload)
	}
	writeClientFrameUpstream := func(msgType coderws.MessageType, payload []byte) error {
		isResponseCreate := isClientResponseCreateFrame(msgType, payload)
		if isResponseCreate {
			state.setRequestModel(strings.TrimSpace(gjson.GetBytes(payload, "model").String()))
			turnStartedAt := time.Time{}
			if options.TakeNextTurnStartedAt != nil {
				turnStartedAt = options.TakeNextTurnStartedAt()
			}
			if turnStartedAt.IsZero() {
				turnStartedAt = nowFn()
			}
			state.setPendingTurnStartedAt(turnStartedAt)
			state.turnStartUnixNano.Store(turnStartedAt.UnixNano())
			state.nextTurnIndex++
			state.pendingTurnIndex.Store(int64(state.nextTurnIndex))
			if options.OnTurnStart != nil {
				if err := options.OnTurnStart(state.nextTurnIndex, turnStartedAt); err != nil {
					return err
				}
			}
			// The policy-enforcing client connection has accepted this turn.
			// Reset before the write so an immediate upstream response cannot race
			// with the transport returning from WriteFrame.
			state.turnWroteDownstream.Store(false)
		}
		err := writeUpstream(msgType, payload)
		if err != nil && isResponseCreate {
			// The relay exits on this error, but retain the previous turn's state
			// for accurate diagnostics while the two relay goroutines settle.
			state.turnWroteDownstream.Store(true)
		}
		return err
	}
	writeClient := func(msgType coderws.MessageType, payload []byte) error {
		// 下行写超时故意不挂在 relayCtx 上：coder/websocket 在已武装的 write
		// ctx 被取消时会直接硬关连接（context.AfterFunc 的 stop 不等待执行中
		// 的回调），外部取消若落在一次已成功写入的解除武装窗口内，会连同尚未
		// 发出的 close 帧一起冲掉，客户端只能看到裸 EOF 而收不到关闭码。与读
		// 侧 conn.Read(context.Background()) 同理，取消路径的连接回收由各退出
		// 分支的显式 Close/CloseNow 兜底。
		writeCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		return clientConn.WriteFrame(writeCtx, msgType, payload)
	}

	clientToUpstreamFrames := &atomic.Int64{}
	upstreamToClientFrames := &atomic.Int64{}
	droppedDownstreamFrames := &atomic.Int64{}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:        "relay_start",
		PayloadBytes: len(firstClientMessage),
		MessageType:  relayMessageTypeString(firstMessageType),
	})

	if options.FirstMessageSent {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:        "write_first_message_skipped",
			Direction:    "client_to_upstream",
			MessageType:  relayMessageTypeString(firstMessageType),
			PayloadBytes: len(firstClientMessage),
		})
	} else {
		if isClientResponseCreateFrame(firstMessageType, firstClientMessage) && options.FirstTurnStartedAt.IsZero() {
			// For a message Relay writes itself, take the origin immediately before
			// invoking the turn-start hook and WriteFrame.
			firstTurnStartedAt = nowFn()
			state.setPendingTurnStartedAt(firstTurnStartedAt)
			state.turnStartUnixNano.Store(firstTurnStartedAt.UnixNano())
		}
		if isClientResponseCreateFrame(firstMessageType, firstClientMessage) && options.OnTurnStart != nil {
			if err := options.OnTurnStart(1, firstTurnStartedAt); err != nil {
				result.Duration = nowFn().Sub(startAt)
				closeUpstream()
				return result, &RelayExit{Stage: "write_upstream", Err: err}
			}
		}
		if err := writeUpstream(firstMessageType, firstClientMessage); err != nil {
			result.Duration = nowFn().Sub(startAt)
			closeUpstream()
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:        "write_first_message_failed",
				Direction:    "client_to_upstream",
				MessageType:  relayMessageTypeString(firstMessageType),
				PayloadBytes: len(firstClientMessage),
				Error:        err.Error(),
			})
			return result, &RelayExit{Stage: "write_upstream", Err: err}
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:        "write_first_message_ok",
			Direction:    "client_to_upstream",
			MessageType:  relayMessageTypeString(firstMessageType),
			PayloadBytes: len(firstClientMessage),
		})
	}
	clientToUpstreamFrames.Add(1)
	markActivity()

	exitCh := make(chan relayExitSignal, 3)
	dropDownstreamWrites := atomic.Bool{}
	clientReaderStarted := atomic.Bool{}
	startClientReader := func() {
		if !clientReaderStarted.CompareAndSwap(false, true) {
			return
		}
		go runClientToUpstream(relayCtx, clientConn, options.ReadClientFrame, writeClientFrameUpstream, markActivity, clientToUpstreamFrames, onTrace, exitCh)
	}
	if !options.StartClientAfterFirstDownstream {
		startClientReader()
	}
	upstreamDone := make(chan struct{})
	go func() {
		defer close(upstreamDone)
		runUpstreamToClient(
			relayCtx,
			upstreamConn,
			writeClient,
			startAt,
			nowFn,
			state,
			options.OnUsageParseFailure,
			options.OnTurnComplete,
			options.BeforeWriteClient,
			options.BeforeClientWrite,
			options.AfterClientWrite,
			func(msgType coderws.MessageType, payload []byte) {
				if options.StartClientAfterFirstDownstream {
					startClientReader()
				}
			},
			&dropDownstreamWrites,
			upstreamToClientFrames,
			droppedDownstreamFrames,
			markActivity,
			onTrace,
			exitCh,
		)
	}()
	go runIdleWatchdog(relayCtx, nowFn, options.IdleTimeout, &lastActivity, onTrace, exitCh)

	firstExit := <-exitCh
	// An outer ingress cancellation is a control-plane close, not a graceful
	// upstream disconnect. Leave the client connection open here so the
	// adapter can emit the precise lease/request close code. Internal
	// relayCancel does not cancel ctx and therefore does not take this path.
	if ctx.Err() != nil {
		firstExit.graceful = false
	}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:           "first_exit",
		Direction:       relayDirectionFromStage(firstExit.stage),
		Graceful:        firstExit.graceful,
		WroteDownstream: firstExit.wroteDownstream,
		Error:           relayErrorString(firstExit.err),
	})
	drainClient := firstExit.stage == "read_client" && firstExit.graceful
	if firstExit.stage == "read_client" && ctx.Err() == nil && options.ShouldDrainClientReadError != nil {
		drainClient = drainClient || options.ShouldDrainClientReadError(firstExit.err)
	}
	// Publish client-first drain before invoking adapter hooks: the upstream
	// reader may already be returning a final frame while this hook runs.
	if drainClient {
		dropDownstreamWrites.Store(true)
	}
	if options.BeforeRelayCancel != nil {
		options.BeforeRelayCancel(RelayExit{
			Stage:           firstExit.stage,
			Err:             firstExit.err,
			Graceful:        firstExit.graceful,
			WroteDownstream: firstExit.wroteDownstream,
		})
	}
	combinedWroteDownstream := firstExit.wroteDownstream
	secondExit := relayExitSignal{graceful: true}
	hasSecondExit := false

	// 客户端断开或指定帧被拒后，短窗口读取已接纳轮次的 usage/terminal。
	if drainClient {
		dropDownstreamWrites.Store(true)
		secondExit, hasSecondExit = waitRelayExit(exitCh, drainTimeout)
	} else {
		relayCancel()
		closeUpstream()
		if clientReaderStarted.Load() {
			secondExit, hasSecondExit = waitRelayExit(exitCh, 200*time.Millisecond)
		}
	}
	if hasSecondExit {
		combinedWroteDownstream = combinedWroteDownstream || secondExit.wroteDownstream
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "second_exit",
			Direction:       relayDirectionFromStage(secondExit.stage),
			Graceful:        secondExit.graceful,
			WroteDownstream: secondExit.wroteDownstream,
			Error:           relayErrorString(secondExit.err),
		})
	}

	relayCancel()
	closeUpstream()
	// ReadFrame observes relayCtx cancellation and Close is the transport-level
	// fallback. Join the reader before touching relayState or firing the final
	// turn callback; otherwise a late read can race Relay's result settlement.
	<-upstreamDone

	emitTurnComplete(options.OnTurnComplete, state, finalizePendingBareError(state, nowFn()))
	enrichResult(&result, state, nowFn().Sub(startAt))
	result.ClientToUpstreamFrames = clientToUpstreamFrames.Load()
	result.UpstreamToClientFrames = upstreamToClientFrames.Load()
	result.DroppedDownstreamFrames = droppedDownstreamFrames.Load()
	if options.FirstMessageSent && firstExit.stage == "read_client" && firstExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_client_closed",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		return result, nil
	}
	if firstExit.stage == "read_client" && firstExit.graceful {
		stage := "client_disconnected"
		exitErr := firstExit.err
		if hasSecondExit && !secondExit.graceful {
			stage = secondExit.stage
			exitErr = secondExit.err
		}
		if exitErr == nil {
			exitErr = io.EOF
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(exitErr),
		})
		return result, &RelayExit{
			Stage:           stage,
			Err:             exitErr,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if firstExit.graceful && (!hasSecondExit || secondExit.graceful) {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_complete",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		_ = clientConn.Close()
		return result, nil
	}
	if !firstExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(firstExit.stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(firstExit.err),
		})
		return result, &RelayExit{
			Stage:           firstExit.stage,
			Err:             firstExit.err,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if hasSecondExit && !secondExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(secondExit.stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(secondExit.err),
		})
		return result, &RelayExit{
			Stage:           secondExit.stage,
			Err:             secondExit.err,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if options.FirstMessageSent {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_client_closed",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		return result, nil
	}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:           "relay_complete",
		Graceful:        true,
		WroteDownstream: combinedWroteDownstream,
	})
	_ = clientConn.Close()
	return result, nil
}

func isClientResponseCreateFrame(msgType coderws.MessageType, payload []byte) bool {
	if msgType != coderws.MessageText && msgType != coderws.MessageBinary {
		return false
	}
	return strings.TrimSpace(gjson.GetBytes(payload, "type").String()) == "response.create"
}

func runClientToUpstream(
	ctx context.Context,
	clientConn FrameConn,
	readClientFrame func(context.Context, FrameConn) (coderws.MessageType, []byte, error),
	writeUpstream func(msgType coderws.MessageType, payload []byte) error,
	markActivity func(),
	forwardedFrames *atomic.Int64,
	onTrace func(event RelayTraceEvent),
	exitCh chan<- relayExitSignal,
) {
	if readClientFrame == nil {
		readClientFrame = func(ctx context.Context, conn FrameConn) (coderws.MessageType, []byte, error) {
			return conn.ReadFrame(ctx)
		}
	}
	for {
		msgType, payload, err := readClientFrame(ctx, clientConn)
		if err != nil {
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:     "read_client_failed",
				Direction: "client_to_upstream",
				Error:     err.Error(),
				Graceful:  isDisconnectError(err),
			})
			exitCh <- relayExitSignal{stage: "read_client", err: err, graceful: isDisconnectError(err)}
			return
		}
		markActivity()
		if err := writeUpstream(msgType, payload); err != nil {
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:        "write_upstream_failed",
				Direction:    "client_to_upstream",
				MessageType:  relayMessageTypeString(msgType),
				PayloadBytes: len(payload),
				Error:        err.Error(),
			})
			exitCh <- relayExitSignal{stage: "write_upstream", err: err}
			return
		}
		if forwardedFrames != nil {
			forwardedFrames.Add(1)
		}
		markActivity()
	}
}

func runUpstreamToClient(
	ctx context.Context,
	upstreamConn FrameConn,
	writeClient func(msgType coderws.MessageType, payload []byte) error,
	startAt time.Time,
	nowFn func() time.Time,
	state *relayState,
	onUsageParseFailure func(eventType string, usageRaw string),
	onTurnComplete func(turn RelayTurnResult),
	beforeWriteClient func(msgType coderws.MessageType, payload []byte, wroteDownstream bool) error,
	beforeClientWrite func(msgType coderws.MessageType, payload []byte),
	afterClientWrite func(msgType coderws.MessageType, payload []byte, writeErr error),
	afterWriteClient func(msgType coderws.MessageType, payload []byte),
	dropDownstreamWrites *atomic.Bool,
	forwardedFrames *atomic.Int64,
	droppedFrames *atomic.Int64,
	markActivity func(),
	onTrace func(event RelayTraceEvent),
	exitCh chan<- relayExitSignal,
) {
	wroteDownstream := false
	for {
		msgType, payload, err := upstreamConn.ReadFrame(ctx)
		if err != nil {
			settled := state.hasCompletedTurn && (state.terminalEventType == "response.completed" || state.terminalEventType == "response.done") && !state.hasUnfinishedTurn() && state.pendingBareError == nil
			emitTurnComplete(onTurnComplete, state, finalizePendingBareError(state, nowFn()))
			// A transport close cannot retroactively fail a settled business turn.
			// A newly admitted turn or pending error still follows the failure path.
			graceful := settled || isDisconnectError(err)
			// A clean WebSocket close only describes the transport handshake. Once
			// the upstream has started a Responses turn, success still requires a
			// terminal protocol event. Treat an early 1000/EOF as a relay failure so
			// the adapter does not report relay_completed with an active turn.
			if graceful && state.hasUnfinishedTurn() {
				graceful = false
				err = fmt.Errorf("upstream websocket closed before terminal event: %w", err)
			}
			if state.onUpstreamReadExit != nil {
				state.onUpstreamReadExit(RelayExit{Stage: "read_upstream", Err: err, Graceful: graceful, WroteDownstream: wroteDownstream})
			}
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:           "read_upstream_failed",
				Direction:       "upstream_to_client",
				Error:           err.Error(),
				Graceful:        graceful,
				WroteDownstream: wroteDownstream,
			})
			exitCh <- relayExitSignal{
				stage:           "read_upstream",
				err:             err,
				graceful:        graceful,
				wroteDownstream: wroteDownstream,
			}
			return
		}
		markActivity()
		if beforeWriteClient != nil {
			wroteDownstreamInTurn := wroteDownstream
			if state != nil {
				wroteDownstreamInTurn = state.turnWroteDownstream.Load()
			}
			if err := beforeWriteClient(msgType, payload, wroteDownstreamInTurn); err != nil {
				emitRelayTrace(onTrace, RelayTraceEvent{
					Stage:           "upstream_message_rejected",
					Direction:       "upstream_to_client",
					MessageType:     relayMessageTypeString(msgType),
					PayloadBytes:    len(payload),
					WroteDownstream: wroteDownstream,
					Error:           err.Error(),
				})
				exitCh <- relayExitSignal{
					stage:           "upstream_message",
					err:             err,
					wroteDownstream: wroteDownstream,
				}
				return
			}
		}
		observedEvent := observedUpstreamEvent{}
		switch msgType {
		case coderws.MessageText:
			eventType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
			if shouldFinalizePendingBareError(state, payload, eventType) {
				emitTurnComplete(onTurnComplete, state, finalizePendingBareError(state, nowFn()))
			}
			state.messageFirstByteAt = time.Time{}
			if timed, ok := upstreamConn.(interface{ MessageFirstByteAt() time.Time }); ok {
				state.messageFirstByteAt = timed.MessageFirstByteAt()
			}
			observedEvent = observeUpstreamMessage(state, payload, startAt, nowFn, onUsageParseFailure)
		case coderws.MessageBinary:
			// Binary frames remain opaque for usage/result observation, but a JSON
			// terminal still settles relay lifecycle. Otherwise the pending-turn
			// disconnect guard would turn an already-delivered terminal into a false
			// missing-terminal failure when the upstream closes normally.
			if isTerminalEvent(strings.TrimSpace(gjson.GetBytes(payload, "type").String())) {
				state.consumePendingTurnStartedAt()
				openAIWSRelayDiscardActiveTurnTiming(state)
			}
		}
		if dropDownstreamWrites != nil && dropDownstreamWrites.Load() {
			if droppedFrames != nil {
				droppedFrames.Add(1)
			}
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:           "drop_downstream_frame",
				Direction:       "upstream_to_client",
				MessageType:     relayMessageTypeString(msgType),
				PayloadBytes:    len(payload),
				WroteDownstream: wroteDownstream,
			})
			emitTurnComplete(onTurnComplete, state, observedEvent)
			if observedEvent.terminal {
				exitCh <- relayExitSignal{
					stage:           "drain_terminal",
					graceful:        true,
					wroteDownstream: wroteDownstream,
				}
				return
			}
			markActivity()
			continue
		}
		if beforeClientWrite != nil {
			beforeClientWrite(msgType, payload)
		}
		writeErr := writeClient(msgType, payload)
		if afterClientWrite != nil {
			afterClientWrite(msgType, payload, writeErr)
		}
		emitTurnComplete(onTurnComplete, state, observedEvent)
		if writeErr != nil {
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:           "write_client_failed",
				Direction:       "upstream_to_client",
				MessageType:     relayMessageTypeString(msgType),
				PayloadBytes:    len(payload),
				WroteDownstream: wroteDownstream,
				Error:           writeErr.Error(),
			})
			exitCh <- relayExitSignal{stage: "write_client", err: writeErr, wroteDownstream: wroteDownstream}
			return
		}
		wroteDownstream = true
		if state != nil {
			state.turnWroteDownstream.Store(true)
		}
		if afterWriteClient != nil {
			afterWriteClient(msgType, payload)
		}
		if forwardedFrames != nil {
			forwardedFrames.Add(1)
		}
		markActivity()
	}
}

func runIdleWatchdog(
	ctx context.Context,
	nowFn func() time.Time,
	idleTimeout time.Duration,
	lastActivity *atomic.Int64,
	onTrace func(event RelayTraceEvent),
	exitCh chan<- relayExitSignal,
) {
	if idleTimeout <= 0 {
		return
	}
	checkInterval := minDuration(idleTimeout/4, 5*time.Second)
	if checkInterval < time.Second {
		checkInterval = time.Second
	}
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			last := time.Unix(0, lastActivity.Load())
			if nowFn().Sub(last) < idleTimeout {
				continue
			}
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:     "idle_timeout_triggered",
				Direction: "watchdog",
				Error:     context.DeadlineExceeded.Error(),
			})
			exitCh <- relayExitSignal{stage: "idle_timeout", err: context.DeadlineExceeded}
			return
		}
	}
}

func emitRelayTrace(onTrace func(event RelayTraceEvent), event RelayTraceEvent) {
	if onTrace == nil {
		return
	}
	onTrace(event)
}

func relayMessageTypeString(msgType coderws.MessageType) string {
	switch msgType {
	case coderws.MessageText:
		return "text"
	case coderws.MessageBinary:
		return "binary"
	default:
		return "unknown(" + strconv.Itoa(int(msgType)) + ")"
	}
}

func relayDirectionFromStage(stage string) string {
	switch stage {
	case "read_client", "write_upstream":
		return "client_to_upstream"
	case "read_upstream", "write_client", "drain_terminal":
		return "upstream_to_client"
	case "idle_timeout":
		return "watchdog"
	default:
		return ""
	}
}

func relayErrorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func markRelayPayloadFirstByte(state *relayState, turn *relayTurnTiming) {
	if turn == nil || turn.firstByteMarked || turn.firstTokenMs != nil || state.messageFirstByteAt.IsZero() || state.messageFirstByteAt.Before(turn.startAt) {
		return
	}
	turn.firstByteMarked = true
	turn.firstByteAt = state.messageFirstByteAt
	if state.onFirstByte != nil {
		state.onFirstByte(turn.turnIndex, turn.firstByteAt)
	}
}

func observeUpstreamMessage(
	state *relayState,
	message []byte,
	startAt time.Time,
	nowFn func() time.Time,
	onUsageParseFailure func(eventType string, usageRaw string),
) observedUpstreamEvent {
	if state == nil || len(message) == 0 {
		return observedUpstreamEvent{}
	}
	// Untyped/partial payloads still carry B, but never T. Bind only to an
	// already pending/active turn; response-scoped frames are checked below.
	if !gjson.ValidBytes(message) || strings.TrimSpace(gjson.GetBytes(message, "type").String()) == "" {
		turn := state.activeTurn
		if turn == nil && state.pendingTurnStart.Load() != nil {
			turn = openAIWSRelayEnsureActiveTurn(state, nowFn())
		}
		markRelayPayloadFirstByte(state, turn)
		return observedUpstreamEvent{}
	}
	values := gjson.GetManyBytes(message, "type", "response.id", "response_id", "id")
	eventType := strings.TrimSpace(values[0].String())
	if eventType == "" {
		return observedUpstreamEvent{}
	}
	responseID := strings.TrimSpace(values[1].String())
	if responseID == "" {
		responseID = strings.TrimSpace(values[2].String())
	}
	// 仅 terminal 事件兜底读取顶层 id，避免把 event_id 当成 response_id 关联到 turn。
	if responseID == "" && isTerminalEvent(eventType) {
		responseID = strings.TrimSpace(values[3].String())
	}
	if responseID != "" {
		if _, completed := state.completedResponseIDs[responseID]; completed {
			return observedUpstreamEvent{}
		}
	}
	now := nowFn()
	meaningful := isResponseScopedRelayEvent(eventType) && (eventType != "error" || IsMeaningfulEvent(eventType, message))
	parsedUsage := parseUsageAndAccumulate(state, message, eventType, onUsageParseFailure)
	observed := observedUpstreamEvent{
		eventType:  eventType,
		responseID: responseID,
		usage:      parsedUsage,
	}
	var turnTiming *relayTurnTiming
	if responseID != "" && isResponseScopedRelayEvent(eventType) {
		turnTiming = openAIWSRelayGetOrInitTurnTimingForEvent(state, responseID, eventType, now)
	} else if responseID == "" && isResponseScopedRelayEvent(eventType) {
		// delta 等 token 事件不携带 response.id，归属当前活跃 turn。
		turnTiming = state.activeTurn
		if turnTiming == nil && meaningful {
			turnTiming = openAIWSRelayEnsureActiveTurn(state, now)
		}
	}
	if turnTiming == nil && responseID == "" && state.pendingTurnStart.Load() != nil {
		turnTiming = openAIWSRelayEnsureActiveTurn(state, now)
	}
	if turnTiming == nil && responseID == "" {
		turnTiming = state.activeTurn
	}
	if turnTiming != nil {
		observed.turnIndex = turnTiming.turnIndex
	}
	markRelayPayloadFirstByte(state, turnTiming)
	if turnTiming != nil && state.startsFirstToken(eventType, message) {
		if state.firstTokenMs == nil {
			ms := int(now.Sub(startAt).Milliseconds())
			if ms >= 0 {
				state.firstTokenMs = &ms
			}
		}
		// 每个 turn 在同一首 token 时刻记录 T-R 与 T-B，独立于其他 turn。
		if turnTiming.firstTokenMs == nil {
			ms := int(now.Sub(turnTiming.startAt).Milliseconds())
			if ms >= 0 {
				turnTiming.firstTokenMs = &ms
				turnTiming.streamFirstEventMs = openAIWSRelayStreamFirstEventMs(now, turnTiming.firstByteAt)
				if state.streamFirstEventMs == nil {
					state.streamFirstEventMs = openAIWSRelayCloneIntPtr(turnTiming.streamFirstEventMs)
				}
			}
		}
	}
	observeRelayTurnResponseModel(turnTiming, firstRelayResponseModel(message), isTerminalEvent(eventType))
	if !isTerminalEvent(eventType) {
		return observed
	}
	if turnTiming != nil && turnTiming.finishedAt.IsZero() {
		turnTiming.finishedAt = now
	}
	observeRelayTurnResponseServiceTier(turnTiming, firstRelayResponseServiceTier(message))
	state.terminalEventType = eventType
	if eventType == "error" {
		// Some Responses servers emit error immediately before response.failed.
		// Defer turn settlement so the authoritative failed usage can replace
		// this fallback instead of billing both terminal frames.
		if observed.responseID == "" {
			observed.responseID = openAIWSRelayActiveTurnID(state)
		}
		pending := observed
		state.pendingBareError = &pending
		return observed
	}
	state.pendingBareError = nil
	return finalizeObservedRelayTerminal(state, observed, now)
}

func shouldFinalizePendingBareError(state *relayState, payload []byte, eventType string) bool {
	if state == nil || state.pendingBareError == nil {
		return false
	}
	eventType = strings.TrimSpace(eventType)
	if eventType == "" || eventType == "error" || eventType == "response.failed" {
		return false
	}
	if isTerminalEvent(eventType) || eventType == "response.created" {
		return true
	}
	// Auxiliary provider frames may be interleaved between error and its
	// authoritative response.failed. Only a response event identifying a
	// different turn closes the pending error.
	responseID := strings.TrimSpace(gjson.GetBytes(payload, "response.id").String())
	if responseID == "" || state.pendingBareError.responseID == "" {
		return false
	}
	return responseID != state.pendingBareError.responseID
}

func finalizePendingBareError(state *relayState, now time.Time) observedUpstreamEvent {
	if state == nil || state.pendingBareError == nil {
		return observedUpstreamEvent{}
	}
	observed := *state.pendingBareError
	state.pendingBareError = nil
	return finalizeObservedRelayTerminal(state, observed, now)
}

func finalizeObservedRelayTerminal(state *relayState, observed observedUpstreamEvent, now time.Time) observedUpstreamEvent {
	if state == nil || strings.TrimSpace(observed.eventType) == "" {
		return observedUpstreamEvent{}
	}
	observed.usage = finalizeRelayTurnUsage(state)
	observed.terminal = true
	responseID := strings.TrimSpace(observed.responseID)
	if responseID != "" {
		if state.completedResponseIDs == nil {
			state.completedResponseIDs = make(map[string]struct{})
		}
		state.completedResponseIDs[responseID] = struct{}{}
		state.lastResponseID = responseID
		if turnTiming, ok := openAIWSRelayDeleteTurnTiming(state, responseID); ok {
			observed.turnIndex = turnTiming.turnIndex
			observed.responseModel = relayTurnResponseModel(&turnTiming)
			observed.responseConflict = turnTiming.responseModelConflict
			observed.responseServiceTier = turnTiming.terminalResponseServiceTier
			state.lastResponseModel = observed.responseModel
			state.responseConflict = observed.responseConflict
			state.lastResponseServiceTier = observed.responseServiceTier
			finishedAt := turnTiming.finishedAt
			if finishedAt.IsZero() {
				finishedAt = now
			}
			duration := finishedAt.Sub(turnTiming.startAt)
			if duration < 0 {
				duration = 0
			}
			observed.startedAt = turnTiming.startAt
			observed.duration = duration
			observed.firstToken = openAIWSRelayCloneIntPtr(turnTiming.firstTokenMs)
			observed.streamFirstEvent = openAIWSRelayCloneIntPtr(turnTiming.streamFirstEventMs)
		}
	} else if state.activeTurn != nil {
		turnTiming := state.activeTurn
		for id, timing := range state.turnTimingByID {
			if timing == turnTiming {
				delete(state.turnTimingByID, id)
				break
			}
		}
		state.activeTurn = nil
		state.consumePendingTurnStartedAt()
		finishedAt := turnTiming.finishedAt
		if finishedAt.IsZero() {
			finishedAt = now
		}
		duration := finishedAt.Sub(turnTiming.startAt)
		if duration < 0 {
			duration = 0
		}
		observed.duration = duration
		observed.firstToken = openAIWSRelayCloneIntPtr(turnTiming.firstTokenMs)
		observed.streamFirstEvent = openAIWSRelayCloneIntPtr(turnTiming.streamFirstEventMs)
	} else {
		state.consumePendingTurnStartedAt()
		openAIWSRelayDiscardActiveTurnTiming(state)
	}
	state.lastTurnDuration = observed.duration
	state.hasCompletedTurn = true
	state.firstTokenMs = openAIWSRelayCloneIntPtr(observed.firstToken)
	state.streamFirstEventMs = openAIWSRelayCloneIntPtr(observed.streamFirstEvent)
	return observed
}

func emitTurnComplete(
	onTurnComplete func(turn RelayTurnResult),
	state *relayState,
	observed observedUpstreamEvent,
) {
	if !observed.terminal {
		return
	}
	firstByteSnapshot := FirstByteSnapshot{
		At: observed.firstByteAt,
		Ms: openAIWSRelayCloneIntPtr(observed.firstByteMs),
	}
	if (firstByteSnapshot.At.IsZero() || firstByteSnapshot.Ms == nil) && state != nil && state.firstByteSnapshotForTurn != nil {
		snapshot := state.firstByteSnapshotForTurn(observed.turnIndex)
		if firstByteSnapshot.At.IsZero() {
			firstByteSnapshot.At = snapshot.At
		}
		if firstByteSnapshot.Ms == nil {
			firstByteSnapshot.Ms = openAIWSRelayCloneIntPtr(snapshot.Ms)
		}
	}
	observed.firstByteAt = firstByteSnapshot.At
	observed.firstByteMs = openAIWSRelayCloneIntPtr(firstByteSnapshot.Ms)
	if onTurnComplete == nil {
		return
	}
	responseID := strings.TrimSpace(observed.responseID)
	requestModel := ""
	if state != nil {
		requestModel = state.currentRequestModel()
	}
	onTurnComplete(RelayTurnResult{
		TurnIndex:             observed.turnIndex,
		RequestModel:          requestModel,
		ResponseModel:         observed.responseModel,
		ResponseModelConflict: observed.responseConflict,
		ResponseServiceTier:   observed.responseServiceTier,
		Usage:                 observed.usage,
		RequestID:             responseID,
		TerminalEventType:     observed.eventType,
		StartedAt:             observed.startedAt,
		Duration:              observed.duration,
		FirstTokenMs:          openAIWSRelayCloneIntPtr(observed.firstToken),
		FirstByteAt:           observed.firstByteAt,
		FirstByteMs:           openAIWSRelayCloneIntPtr(observed.firstByteMs),
		FirstByteSnapshot:     FirstByteSnapshot{At: observed.firstByteAt, Ms: openAIWSRelayCloneIntPtr(observed.firstByteMs)},
		StreamFirstEventMs:    openAIWSRelayCloneIntPtr(observed.streamFirstEvent),
	})
}

func firstRelayResponseModel(message []byte) string {
	if len(message) == 0 {
		return ""
	}
	values := gjson.GetManyBytes(message, "response.model", "model")
	for _, value := range values {
		if value.Type != gjson.String {
			continue
		}
		if model := strings.TrimSpace(value.String()); model != "" {
			return model
		}
	}
	return ""
}

func observeRelayTurnResponseModel(turn *relayTurnTiming, model string, terminal bool) {
	if turn == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	current := relayTurnResponseModel(turn)
	if current != "" && !strings.EqualFold(current, model) {
		turn.responseModelConflict = true
	}
	if terminal {
		turn.terminalResponseModel = model
		return
	}
	if turn.firstResponseModel == "" {
		turn.firstResponseModel = model
	}
}

func relayTurnResponseModel(turn *relayTurnTiming) string {
	if turn == nil {
		return ""
	}
	if turn.terminalResponseModel != "" {
		return turn.terminalResponseModel
	}
	return turn.firstResponseModel
}

func firstRelayResponseServiceTier(message []byte) string {
	if len(message) == 0 {
		return ""
	}
	values := gjson.GetManyBytes(message, "response.service_tier", "service_tier")
	for _, value := range values {
		if value.Type != gjson.String {
			continue
		}
		if tier := strings.TrimSpace(value.String()); tier != "" {
			return tier
		}
	}
	return ""
}

func observeRelayTurnResponseServiceTier(turn *relayTurnTiming, tier string) {
	if turn == nil {
		return
	}
	if tier = strings.TrimSpace(tier); tier != "" {
		turn.terminalResponseServiceTier = tier
	}
}

func openAIWSRelayGetOrInitTurnTiming(state *relayState, responseID string, now time.Time) *relayTurnTiming {
	return openAIWSRelayGetOrInitTurnTimingForEvent(state, responseID, "response.created", now)
}

func openAIWSRelayEnsureActiveTurn(state *relayState, now time.Time) *relayTurnTiming {
	if state == nil {
		return nil
	}
	if state.activeTurn != nil && !state.activeTurn.startAt.IsZero() {
		return state.activeTurn
	}
	startAt := state.consumePendingTurnStartedAt()
	if startAt.IsZero() {
		if unixNano := state.turnStartUnixNano.Load(); unixNano > 0 {
			startAt = time.Unix(0, unixNano).UTC()
		} else {
			startAt = now
		}
	}
	turnIndex := int(state.pendingTurnIndex.Swap(0))
	if turnIndex <= 0 {
		turnIndex = state.activeTurnIndex
	}
	if turnIndex <= 0 {
		turnIndex = 1
	}
	timing := &relayTurnTiming{turnIndex: turnIndex, startAt: startAt}
	state.activeTurn = timing
	state.activeTurnIndex = turnIndex
	return timing
}

func openAIWSRelayGetOrInitTurnTimingForEvent(state *relayState, responseID, eventType string, now time.Time) *relayTurnTiming {
	if state == nil || strings.TrimSpace(responseID) == "" {
		return nil
	}
	if state.turnTimingByID == nil {
		state.turnTimingByID = make(map[string]*relayTurnTiming, 8)
	}
	if timing := state.turnTimingByID[responseID]; timing != nil && !timing.startAt.IsZero() {
		return timing
	}

	isCreated := strings.TrimSpace(eventType) == "response.created"
	if !isCreated && state.activeResponseID != "" && state.activeResponseID != responseID {
		// A late frame from an older/unknown response must not consume the
		// pending start belonging to the currently active turn.
		return nil
	}
	if !isCreated && state.activeResponseID == "" {
		if state.activeTurn == nil {
			state.activeTurn = openAIWSRelayEnsureActiveTurn(state, now)
		}
		if state.activeTurn == nil {
			return nil
		}
		state.turnTimingByID[responseID] = state.activeTurn
		state.activeResponseID = responseID
		return state.activeTurn
	}
	if isCreated && state.activeResponseID != "" && state.activeResponseID != responseID {
		// A new response.created explicitly starts a new turn. The old timing
		// remains addressable by its response id until its terminal frame arrives.
		state.activeTurn = nil
		state.activeResponseID = ""
	}

	startAt := time.Time{}
	turnIndex := 0
	if state.activeTurn != nil && state.activeResponseID == "" {
		// A response frame may arrive without response.created in test doubles or
		// provider variants; bind it to the already pending active turn.
		state.turnTimingByID[responseID] = state.activeTurn
		state.activeResponseID = responseID
		return state.activeTurn
	}
	if !isCreated {
		return nil
	}
	startAt = state.consumePendingTurnStartedAt()
	turnIndex = int(state.pendingTurnIndex.Swap(0))
	if turnIndex <= 0 {
		turnIndex = state.activeTurnIndex
	}
	if turnIndex <= 0 {
		turnIndex = 1
	}
	if startAt.IsZero() {
		if unixNano := state.turnStartUnixNano.Load(); unixNano > 0 {
			startAt = time.Unix(0, unixNano).UTC()
		} else {
			startAt = now
		}
	}
	timing := &relayTurnTiming{turnIndex: turnIndex, startAt: startAt}
	state.turnTimingByID[responseID] = timing
	state.activeTurn = timing
	state.activeTurnIndex = turnIndex
	state.activeResponseID = responseID
	return timing
}

func (s *relayState) setPendingTurnStartedAt(startedAt time.Time) {
	if s == nil || startedAt.IsZero() {
		return
	}
	startedAtCopy := startedAt
	s.pendingTurnStart.Store(&startedAtCopy)
}

func (s *relayState) consumePendingTurnStartedAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	startedAt := s.pendingTurnStart.Swap(nil)
	if startedAt == nil {
		return time.Time{}
	}
	return *startedAt
}

func (s *relayState) hasUnfinishedTurn() bool {
	if s == nil {
		return false
	}
	return s.pendingTurnStart.Load() != nil || s.activeTurn != nil
}

func openAIWSRelayDeleteTurnTiming(state *relayState, responseID string) (relayTurnTiming, bool) {
	if state == nil || state.turnTimingByID == nil {
		return relayTurnTiming{}, false
	}
	timing, ok := state.turnTimingByID[responseID]
	if !ok || timing == nil {
		return relayTurnTiming{}, false
	}
	delete(state.turnTimingByID, responseID)
	if state.activeTurn == timing {
		state.activeTurn = nil
	}
	if state.activeResponseID == responseID {
		state.activeResponseID = ""
	}
	return *timing, true
}

func openAIWSRelayDiscardActiveTurnTiming(state *relayState) {
	if state == nil || state.activeTurn == nil {
		return
	}
	active := state.activeTurn
	for responseID, timing := range state.turnTimingByID {
		if timing == active {
			delete(state.turnTimingByID, responseID)
		}
	}
	state.activeTurn = nil
	state.activeResponseID = ""
}

func openAIWSRelayActiveTurnID(state *relayState) string {
	if state == nil || state.activeTurn == nil {
		return ""
	}
	for responseID, timing := range state.turnTimingByID {
		if timing == state.activeTurn {
			return responseID
		}
	}
	return ""
}

func openAIWSRelayCloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	cloned := *v
	return &cloned
}

func openAIWSRelayFirstByteAt(provider func() time.Time) time.Time {
	if provider == nil {
		return time.Time{}
	}
	return provider()
}

func openAIWSRelayStreamFirstEventMs(outputAt, firstByteAt time.Time) *int {
	if firstByteAt.IsZero() || outputAt.Before(firstByteAt) {
		return nil
	}
	streamMs := int(outputAt.Sub(firstByteAt).Milliseconds())
	return &streamMs
}

func parseUsageAndAccumulate(
	state *relayState,
	message []byte,
	eventType string,
	onParseFailure func(eventType string, usageRaw string),
) Usage {
	if state == nil || len(message) == 0 || !shouldParseUsage(eventType) || !bytes.Contains(message, []byte(`"usage"`)) {
		return Usage{}
	}
	usageResult := gjson.GetBytes(message, "response.usage")
	if !usageResult.Exists() {
		usageResult = gjson.GetBytes(message, "usage")
	}
	if !usageResult.Exists() {
		return Usage{}
	}
	usageRaw := strings.TrimSpace(usageResult.Raw)
	if usageRaw == "" || !strings.HasPrefix(usageRaw, "{") {
		recordUsageParseFailure()
		if onParseFailure != nil {
			onParseFailure(eventType, usageRaw)
		}
		return Usage{}
	}

	inputResult := usageResult.Get("input_tokens")
	if !inputResult.Exists() {
		inputResult = usageResult.Get("prompt_tokens")
	}
	outputResult := usageResult.Get("output_tokens")
	if !outputResult.Exists() {
		outputResult = usageResult.Get("completion_tokens")
	}
	cachedResult := usageResult.Get("input_tokens_details.cached_tokens")
	if !cachedResult.Exists() {
		cachedResult = usageResult.Get("prompt_tokens_details.cached_tokens")
	}
	imageTokens := usageResult.Get("output_tokens_details.image_tokens").Int()
	if imageTokens == 0 {
		imageTokens = usageResult.Get("completion_tokens_details.image_tokens").Int()
	}
	imageInputTokens := usageResult.Get("input_tokens_details.image_tokens").Int()
	if imageInputTokens <= 0 {
		imageInputTokens = usageResult.Get("prompt_tokens_details.image_tokens").Int()
	}
	// 与 HTTP Responses 同口径：usage 缺图片计数时由托管工具 tool_usage.image_gen 回填。
	imageGen := gjson.GetBytes(message, "response.tool_usage.image_gen")
	if !imageGen.Exists() {
		imageGen = gjson.GetBytes(message, "tool_usage.image_gen")
	}
	if imageTokens <= 0 {
		imageTokens = max(imageGen.Get("output_tokens_details.image_tokens").Int(), 0)
	}
	if imageInputTokens <= 0 {
		imageInputTokens = max(imageGen.Get("input_tokens_details.image_tokens").Int(), 0)
	}
	thinkingTokens := usageIntWithZeroFallback(
		usageResult,
		"output_tokens_details.reasoning_tokens",
		"output_tokens_details.thinking_tokens",
		"completion_tokens_details.reasoning_tokens",
		"completion_tokens_details.thinking_tokens",
		"thinking_tokens",
	)
	if thinkingTokens == 0 {
		thinkingTokens = usageIntWithZeroFallback(gjson.GetBytes(message, "response"), "thinking_tokens")
	}

	requireTotals := isTerminalEvent(strings.TrimSpace(eventType))
	inputTokens, inputOK := parseUsageIntField(inputResult, requireTotals)
	outputTokens, outputOK := parseUsageIntField(outputResult, requireTotals)
	cachedTokens, cachedOK := parseUsageIntField(cachedResult, false)
	if !inputOK || !outputOK || !cachedOK {
		recordUsageParseFailure()
		if onParseFailure != nil {
			onParseFailure(eventType, usageRaw)
		}
		// 解析失败时不做部分字段累加，避免计费 usage 出现“半有效”状态。
		return Usage{}
	}
	reasoningTokens := usageResult.Get("output_tokens_details.reasoning_tokens").Int()
	if reasoningTokens == 0 {
		reasoningTokens = usageResult.Get("completion_tokens_details.reasoning_tokens").Int()
	}
	if reasoningTokens > 0 {
		outputTokens = int(xai.IncludeIndependentReasoningTokens(
			int64(inputTokens), int64(outputTokens), usageResult.Get("total_tokens").Int(), reasoningTokens,
		))
	}
	parsedUsage := Usage{
		InputTokens:              inputTokens,
		ImageInputTokens:         int(imageInputTokens),
		OutputTokens:             outputTokens,
		CacheCreationInputTokens: openAICacheCreationTokensFromUsage(usageResult),
		CacheReadInputTokens:     cachedTokens,
		ImageOutputTokens:        int(imageTokens),
		ThinkingTokens:           thinkingTokens,
	}

	if isTerminalEvent(strings.TrimSpace(eventType)) {
		if relayUsageHasTokens(parsedUsage) || !relayUsageHasTokens(state.turnUsage) {
			state.turnUsage = parsedUsage
		}
	} else {
		mergeRelayUsageNonZero(&state.turnUsage, parsedUsage)
		return Usage{}
	}
	return parsedUsage
}

func relayUsageHasTokens(usage Usage) bool {
	return usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.CacheCreationInputTokens > 0 || usage.CacheReadInputTokens > 0 ||
		usage.ImageInputTokens > 0 || usage.ImageOutputTokens > 0 || usage.ThinkingTokens > 0
}

func mergeRelayUsageNonZero(dst *Usage, src Usage) {
	if dst == nil {
		return
	}
	if src.InputTokens > 0 {
		dst.InputTokens = src.InputTokens
	}
	if src.OutputTokens > 0 {
		dst.OutputTokens = src.OutputTokens
	}
	if src.CacheCreationInputTokens > 0 {
		dst.CacheCreationInputTokens = src.CacheCreationInputTokens
	}
	if src.CacheReadInputTokens > 0 {
		dst.CacheReadInputTokens = src.CacheReadInputTokens
	}
	if src.ImageInputTokens > 0 {
		dst.ImageInputTokens = src.ImageInputTokens
	}
	if src.ImageOutputTokens > 0 {
		dst.ImageOutputTokens = src.ImageOutputTokens
	}
	if src.ThinkingTokens > 0 {
		dst.ThinkingTokens = src.ThinkingTokens
	}
}

func finalizeRelayTurnUsage(state *relayState) Usage {
	if state == nil {
		return Usage{}
	}
	turnUsage := state.turnUsage
	state.usage.InputTokens += turnUsage.InputTokens
	state.usage.ImageInputTokens += turnUsage.ImageInputTokens
	state.usage.OutputTokens += turnUsage.OutputTokens
	state.usage.CacheCreationInputTokens += turnUsage.CacheCreationInputTokens
	state.usage.CacheReadInputTokens += turnUsage.CacheReadInputTokens
	state.usage.ImageOutputTokens += turnUsage.ImageOutputTokens
	state.usage.ThinkingTokens += turnUsage.ThinkingTokens
	state.turnUsage = Usage{}
	return turnUsage
}

func usageIntWithZeroFallback(root gjson.Result, paths ...string) int {
	for _, path := range paths {
		value := int(root.Get(path).Int())
		if value > 0 {
			return value
		}
	}
	return 0
}

func parseUsageIntField(value gjson.Result, required bool) (int, bool) {
	if !value.Exists() {
		return 0, !required
	}
	if value.Type != gjson.Number {
		return 0, false
	}
	return int(value.Int()), true
}

func openAICacheCreationTokensFromUsage(value gjson.Result) int {
	for _, field := range []string{
		"input_tokens_details.cache_write_tokens",
		"prompt_tokens_details.cache_write_tokens",
		"input_tokens_details.cache_creation_tokens",
		"prompt_tokens_details.cache_creation_tokens",
	} {
		result := value.Get(field)
		if result.Exists() {
			return max(int(result.Int()), 0)
		}
	}
	for _, field := range []string{
		"cache_write_tokens",
		"cache_creation_input_tokens",
		"cache_write_input_tokens",
		"cache_creation_tokens",
	} {
		if tokens := int(value.Get(field).Int()); tokens > 0 {
			return tokens
		}
	}
	return 0
}

func enrichResult(result *RelayResult, state *relayState, duration time.Duration) {
	if result == nil {
		return
	}
	result.Duration = duration
	if state == nil {
		return
	}
	if state.hasCompletedTurn {
		result.Duration = state.lastTurnDuration
	}
	result.RequestModel = state.currentRequestModel()
	result.ResponseModel = state.lastResponseModel
	result.ResponseModelConflict = state.responseConflict
	result.ResponseServiceTier = state.lastResponseServiceTier
	result.Usage = state.usage
	result.RequestID = state.lastResponseID
	result.TerminalEventType = state.terminalEventType
	result.FirstTokenMs = openAIWSRelayCloneIntPtr(state.firstTokenMs)
	result.StreamFirstEventMs = openAIWSRelayCloneIntPtr(state.streamFirstEventMs)
}

func (s *relayState) setRequestModel(model string) {
	if s == nil || model == "" {
		return
	}
	s.requestModelMu.Lock()
	s.requestModel = model
	s.requestModelMu.Unlock()
}

func (s *relayState) currentRequestModel() string {
	if s == nil {
		return ""
	}
	s.requestModelMu.RLock()
	defer s.requestModelMu.RUnlock()
	return s.requestModel
}

func isDisconnectError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) {
		return true
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusNormalClosure, coderws.StatusGoingAway, coderws.StatusNoStatusRcvd, coderws.StatusAbnormalClosure:
		return true
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "failed to read frame header: eof") ||
		strings.Contains(message, "unexpected eof") ||
		strings.Contains(message, "use of closed network connection") ||
		strings.Contains(message, "connection reset by peer") ||
		strings.Contains(message, "broken pipe")
}

func isTerminalEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "error", "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func shouldParseUsage(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	if eventType == "error" || isTerminalEvent(eventType) {
		return true
	}
	return strings.HasPrefix(eventType, "response.") && !strings.HasSuffix(eventType, ".delta")
}

func (s *relayState) startsFirstToken(eventType string, message []byte) bool {
	if s.isFirstTokenEvent != nil {
		return !isTerminalEvent(eventType) && s.isFirstTokenEvent(eventType, message)
	}
	return isTokenEvent(eventType)
}

func isTokenEvent(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	return strings.HasSuffix(eventType, ".delta") ||
		eventType == "response.output_text.done" ||
		eventType == "response.function_call_arguments.done"
}

// isVisibleOutputEvent classifies business content independently of token timing.
func isVisibleOutputEvent(eventType string, message []byte) bool {
	if !isTokenEvent(eventType) || len(message) == 0 {
		return false
	}
	for _, path := range []string{"delta", "text", "arguments"} {
		value := gjson.GetBytes(message, path)
		if value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
			return true
		}
	}
	return false
}

// IsMeaningfulEvent reports whether an upstream frame carries business output
// or a definitive business result. Lifecycle/container metadata is excluded.
func isResponseScopedRelayEvent(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	return strings.HasPrefix(eventType, "response.") || eventType == "error"
}

func IsMeaningfulEvent(eventType string, message []byte) bool {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" || len(message) == 0 {
		return false
	}
	switch eventType {
	case "response.created", "response.in_progress",
		"response.output_item.added", "response.output_item.done",
		"response.content_part.added", "response.content_part.done":
		return false
	}
	if isVisibleOutputEvent(eventType, message) {
		return true
	}
	// A typed completion frame is meaningful even when its final text/arguments
	// field is empty; it is the definitive business result for that output item.
	if eventType == "response.output_text.done" || eventType == "response.function_call_arguments.done" {
		return true
	}
	if isTerminalEvent(eventType) {
		if eventType == "response.failed" {
			return true
		}
		if eventType == "error" {
			for _, path := range []string{"error.code", "error.type", "error.message", "response.error.code", "response.error.type", "response.error.message"} {
				if strings.TrimSpace(gjson.GetBytes(message, path).String()) != "" {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

func minDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func waitRelayExit(exitCh <-chan relayExitSignal, timeout time.Duration) (relayExitSignal, bool) {
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	select {
	case sig := <-exitCh:
		return sig, true
	case <-time.After(timeout):
		return relayExitSignal{}, false
	}
}
