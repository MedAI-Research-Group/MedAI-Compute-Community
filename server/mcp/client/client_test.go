package client

import (
	"context"
	"slices"
	"testing"
	"time"

	mcpClient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
)

func newTestClient(t *testing.T) *mcpClient.Client {
	t.Helper()
	const serverName = "gin-vue-admin MCP服务"
	mcpServer := server.NewMCPServer(serverName, "1.0.0")
	mcpServer.AddTool(mcp.NewTool("currentTime",
		mcp.WithDescription("Get the current time"),
		mcp.WithString("timezone", mcp.Required()),
	), func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		timezone, err := request.RequireString("timezone")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("08:00 " + timezone), nil
	})
	mcpServer.AddTool(mcp.NewTool("getNickname",
		mcp.WithDescription("Get a user's nickname"),
		mcp.WithString("username", mcp.Required()),
	), func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		username, err := request.RequireString("username")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("nickname for " + username), nil
	})
	fixture := servertest.NewTestServer(mcpServer)
	t.Cleanup(func() {
		fixture.CloseClientConnections()
		fixture.Close()
	})

	c, err := NewClient(fixture.URL+"/sse", "test-client", "1.0.0", serverName)
	if err != nil {
		t.Fatalf("create MCP client: %v", err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("close MCP client: %v", err)
		}
	})
	return c
}

func TestMcpClientConnection(t *testing.T) {
	c := newTestClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("ping MCP server: %v", err)
	}
}

func TestTools(t *testing.T) {
	c := newTestClient(t)
	for _, tt := range []struct {
		name, argument, value, want string
	}{
		{name: "currentTime", argument: "timezone", value: "UTC+8", want: "08:00 UTC+8"},
		{name: "getNickname", argument: "username", value: "admin", want: "nickname for admin"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			request := mcp.CallToolRequest{}
			request.Params.Name = tt.name
			request.Params.Arguments = map[string]any{tt.argument: tt.value}
			result, err := c.CallTool(ctx, request)
			if err != nil {
				t.Fatalf("call %s: %v", tt.name, err)
			}
			if result.IsError || len(result.Content) != 1 {
				t.Fatalf("call %s returned %+v, want one text result", tt.name, result)
			}
			content, ok := result.Content[0].(mcp.TextContent)
			if !ok || content.Text != tt.want {
				t.Errorf("call %s returned %#v, want text %q", tt.name, result.Content[0], tt.want)
			}
		})
	}
}

func TestGetTools(t *testing.T) {
	c := newTestClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	want := map[string]string{"currentTime": "timezone", "getNickname": "username"}
	for _, tool := range result.Tools {
		argument, ok := want[tool.Name]
		if !ok {
			t.Errorf("unexpected tool %q", tool.Name)
			continue
		}
		if _, ok := tool.InputSchema.Properties[argument]; !ok || !slices.Equal(tool.InputSchema.Required, []string{argument}) {
			t.Errorf("tool %q schema = %+v, want required %q property", tool.Name, tool.InputSchema, argument)
		}
		delete(want, tool.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing tools: %v", want)
	}
}
