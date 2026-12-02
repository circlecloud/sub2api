package handler

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type ideForwardSpy struct{ calls []string }

var errIDEForwardTest = errors.New("IDE failed")

func (s *ideForwardSpy) Forward(context.Context, *gin.Context, *service.Account, []byte, bool) (*service.ForwardResult, error) {
	s.calls = append(s.calls, "messages")
	return nil, errIDEForwardTest
}
func (s *ideForwardSpy) ForwardGemini(context.Context, *gin.Context, *service.Account, string, string, bool, []byte, bool, ...service.ForwardGeminiOption) (*service.ForwardResult, error) {
	s.calls = append(s.calls, "gemini")
	return nil, errIDEForwardTest
}
func (s *ideForwardSpy) ForwardAsChatCompletions(context.Context, *gin.Context, *service.Account, []byte, *service.ParsedRequest) (*service.ForwardResult, error) {
	s.calls = append(s.calls, "chat")
	return nil, errIDEForwardTest
}
func (s *ideForwardSpy) ForwardAsResponses(context.Context, *gin.Context, *service.Account, []byte, *service.ParsedRequest) (*service.ForwardResult, error) {
	s.calls = append(s.calls, "responses")
	return nil, errIDEForwardTest
}

func TestAntigravityRequestModeForwardSelection(t *testing.T) {
	legacy := &service.AntigravityGatewayService{}
	ide := &ideForwardSpy{}
	handler := &GatewayHandler{antigravityGatewayService: legacy, antigravityIDEGatewayService: ide}
	account := &service.Account{Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth}
	require.Same(t, legacy, handler.antigravityForwarder(account))
	account.Extra = map[string]any{service.AntigravityRequestModeExtraKey: "default"}
	require.Same(t, legacy, handler.antigravityForwarder(account))
	account.Extra[service.AntigravityRequestModeExtraKey] = "ide"
	require.Same(t, ide, handler.antigravityForwarder(account))
	forwarder := handler.antigravityForwarder(account)
	_, err := forwarder.Forward(context.Background(), nil, account, nil, false)
	require.ErrorIs(t, err, errIDEForwardTest)
	_, err = forwarder.ForwardGemini(context.Background(), nil, account, "model", "generateContent", false, nil, false)
	require.ErrorIs(t, err, errIDEForwardTest)
	_, err = forwarder.ForwardAsChatCompletions(context.Background(), nil, account, nil, nil)
	require.ErrorIs(t, err, errIDEForwardTest)
	_, err = forwarder.ForwardAsResponses(context.Background(), nil, account, nil, nil)
	require.ErrorIs(t, err, errIDEForwardTest)
	require.Equal(t, []string{"messages", "gemini", "chat", "responses"}, ide.calls)
	handler.antigravityIDEGatewayService = nil
	_, err = handler.antigravityForwarder(account).Forward(context.Background(), nil, account, nil, false)
	require.ErrorIs(t, err, errAntigravityForwarderUnavailable)
	require.False(t, handler.hasAntigravityForwarder(account))
	account.Type = service.AccountTypeAPIKey
	require.Same(t, legacy, handler.antigravityForwarder(account))
}

func TestAntigravityRequestModeAdmissionGroupSnapshot(t *testing.T) {
	ctx := context.Background()
	account := &service.Account{Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth}
	groupID := int64(7)
	require.Equal(t, ctx, antigravityForwardContext(ctx, account, &groupID))
	account.Extra = map[string]any{service.AntigravityRequestModeExtraKey: "ide"}
	ideContext := antigravityForwardContext(ctx, account, &groupID)
	groupID = 9
	selected, ok := service.AntigravityIDEGroupIDFromContext(ideContext)
	require.True(t, ok)
	require.Equal(t, int64(7), *selected)
	selected, ok = service.AntigravityIDEGroupIDFromContext(antigravityForwardContext(ctx, account, nil))
	require.True(t, ok)
	require.Nil(t, selected)
}

func TestAntigravityRequestModeFivePostSelectionBoundaries(t *testing.T) {
	for _, test := range []struct {
		path     string
		expected int
	}{
		{"gateway_handler.go", 2}, {"gemini_v1beta_handler.go", 1}, {"gateway_handler_chat_completions.go", 1}, {"gateway_handler_responses.go", 1},
	} {
		tree, err := parser.ParseFile(token.NewFileSet(), test.path, nil, 0)
		require.NoError(t, err)
		count := 0
		ast.Inspect(tree, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if ok && selector.Sel.Name == "antigravityForwarder" {
				count++
			}
			return true
		})
		require.Equal(t, test.expected, count, test.path)
	}
}
