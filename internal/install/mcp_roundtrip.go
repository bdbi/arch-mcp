package install

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const roundTripProtocol = "2026-07-28"

func registerInstaller[B Backend](server *mcp.Server, tool *mcp.Tool, open func(context.Context) (B, error), prepare func(context.Context, string, B) (*confirmation, Result, error)) {
	pending := &pendingConfirmations{
		steps:    make(map[string]*pendingConfirmation),
		sessions: make(map[*mcp.ServerSession]bool),
		slots:    make(chan struct{}, 16),
	}
	mcp.AddTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest, input input) (*mcp.CallToolResult, Result, error) {
		if err := validateInstallRequest(req, input.Name); err != nil {
			return nil, Result{}, err
		}
		modern := req.ProtocolVersion() == roundTripProtocol
		if req.Params.RequestState != "" || len(req.Params.InputResponses) != 0 {
			if !modern {
				return nil, Result{}, errConfirmationUnavailable
			}
			return pending.resume(ctx, req, input.Name)
		}

		busCtx := ctx
		if modern {
			select {
			case pending.slots <- struct{}{}:
			default:
				return nil, Result{}, errors.New("too many pending installation requests")
			}
			// The same D-Bus sender must survive the MCP response and follow-up.
			busCtx = context.WithoutCancel(ctx)
		}
		backend, err := open(busCtx)
		if err != nil {
			if modern {
				<-pending.slots
			}
			return nil, Result{}, err
		}
		finish := func() {
			_ = backend.Close()
			if modern {
				<-pending.slots
			}
		}
		step, result, err := prepare(ctx, input.Name, backend)
		if modern {
			return pending.respond(ctx, req.Session, input.Name, step, result, err, finish)
		}
		defer finish()
		return confirmLegacy(ctx, req, step, result, err)
	})
}

func confirmLegacy(ctx context.Context, req *mcp.CallToolRequest, step *confirmation, result Result, err error) (*mcp.CallToolResult, Result, error) {
	for err == nil && step != nil {
		promptCtx, cancel := context.WithDeadline(ctx, step.expires)
		answer, promptErr := req.Session.Elicit(promptCtx, step.form)
		expired := promptCtx.Err() != nil
		cancel()
		if promptErr != nil || expired {
			return nil, Result{}, errConfirmationUnavailable
		}
		step, result, err = step.resume(ctx, answer)
	}
	return nil, result, err
}

type pendingConfirmations struct {
	mu       sync.Mutex
	steps    map[string]*pendingConfirmation
	sessions map[*mcp.ServerSession]bool
	slots    chan struct{}
}

type pendingConfirmation struct {
	session *mcp.ServerSession
	name    string
	step    *confirmation
	finish  func()
	timer   *time.Timer
}

func (pending *pendingConfirmations) respond(ctx context.Context, session *mcp.ServerSession, name string, step *confirmation, result Result, err error, finish func()) (*mcp.CallToolResult, Result, error) {
	if err != nil || step == nil {
		finish()
		return nil, result, err
	}
	if ctx.Err() != nil || !time.Now().Before(step.expires) {
		finish()
		return nil, Result{}, errConfirmationUnavailable
	}
	token := rand.Text()
	attempt := &pendingConfirmation{session: session, name: name, step: step, finish: finish}
	pending.mu.Lock()
	attempt.timer = time.AfterFunc(time.Until(step.expires), func() {
		if expired := pending.take(token, session, name); expired != nil {
			expired.finish()
		}
	})
	pending.steps[token] = attempt
	if !pending.sessions[session] {
		pending.sessions[session] = true
		go pending.watchSession(session)
	}
	pending.mu.Unlock()
	return &mcp.CallToolResult{
		InputRequests: mcp.InputRequestMap{"confirm": step.form},
		RequestState:  token,
	}, Result{}, nil
}

func (pending *pendingConfirmations) resume(ctx context.Context, req *mcp.CallToolRequest, name string) (*mcp.CallToolResult, Result, error) {
	attempt := pending.take(req.Params.RequestState, req.Session, name)
	if attempt == nil {
		return nil, Result{}, errConfirmationUnavailable
	}
	answer, _ := req.Params.InputResponses["confirm"].(*mcp.ElicitResult)
	step, result, err := attempt.step.resume(ctx, answer)
	return pending.respond(ctx, req.Session, name, step, result, err, attempt.finish)
}

func (pending *pendingConfirmations) take(token string, session *mcp.ServerSession, name string) *pendingConfirmation {
	pending.mu.Lock()
	defer pending.mu.Unlock()
	attempt := pending.steps[token]
	if attempt == nil || attempt.session != session || attempt.name != name {
		return nil
	}
	delete(pending.steps, token)
	attempt.timer.Stop()
	return attempt
}

func (pending *pendingConfirmations) watchSession(session *mcp.ServerSession) {
	_ = session.Wait()
	pending.mu.Lock()
	delete(pending.sessions, session)
	var closed []*pendingConfirmation
	for token, attempt := range pending.steps {
		if attempt.session == session {
			delete(pending.steps, token)
			attempt.timer.Stop()
			closed = append(closed, attempt)
		}
	}
	pending.mu.Unlock()
	for _, attempt := range closed {
		attempt.finish()
	}
}
