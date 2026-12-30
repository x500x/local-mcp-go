package server

import (
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/agents"
	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/plugin"
	"github.com/x500x/local-mcp-go/internal/pluginrt"
)

type pluginHostSettings struct {
	ToolTimeoutSec int `json:"toolTimeoutSec" title:"Tool Execution Timeout (seconds)" description:"Maximum execution duration for external JS/ESM plugin tool calls" min:"5" max:"1800"`
}

func (s *Server) buildBuiltinManifests() []pluginrt.Manifest {
	return []pluginrt.Manifest{
		{
			ID:        "masking",
			API:       "^1",
			Requires:  []string{"config", "registry"},
			Provides:  []string{"masking"},
			Essential: true,
			Name:      "Privacy Masking",
			NameZh:    "隐私脱敏引擎",
			Sub:       "Local secret, PII, custom keyword, and screenshot OCR redaction with inbound tool-argument restoration.",
			SubZh:     "出站密钥、个人隐私数据、自定义词与截图 OCR 自动打码脱敏，并在工具入参回传时本地还原。",
			SetAt:     "masking",
			Parts:     []pluginrt.Part{{Slot: "nav.sec", Key: "masking"}},
			InUse: func() (int, error) {
				if s.Masking != nil && s.Masking.Wanted() {
					return 1, nil
				}
				return 0, nil
			},
		},
		{
			ID:        "agents",
			API:       "^1",
			Requires:  []string{"config", "registry"},
			Provides:  []string{"agents"},
			Essential: true,
			Name:      "Multi-Agent Orchestrator",
			NameZh:    "多智能体协作编排",
			Sub:       "Local CLI agent dispatch, session transcript inspection, project registry, and cross-agent inbox notifications.",
			SubZh:     "本地多引擎智能体任务派发、会话历史读取、项目注册与智能体消息通知中心（agent_* 工具组）。",
			SetAt:     "overview",
			Parts:     []pluginrt.Part{{Slot: "mcp.tool", Key: "agent_*"}},
		},
		{
			ID:        "upstreams",
			API:       "^1",
			Requires:  []string{"config", "registry"},
			Provides:  []string{"upstreams"},
			Essential: true,
			Name:      "External MCP Router",
			NameZh:    "外部 MCP 聚合路由",
			Sub:       "Aggregates stdio and HTTP upstream MCP servers into LocalMCP's unified tool namespace.",
			SubZh:     "挂载并聚合第三方 stdio / HTTP MCP 服务工具至统一命名空间。",
			SetAt:     "mcp",
			Parts:     []pluginrt.Part{{Slot: "nav.sec", Key: "mcp"}},
			InUse: func() (int, error) {
				if s.Upstreams != nil {
					return len(s.Upstreams.Descriptors()), nil
				}
				return 0, nil
			},
		},
		{
			ID:        "plugin-tools",
			API:       "^1",
			Requires:  []string{"config", "registry", "server"},
			Provides:  []string{"plugin.host"},
			Essential: true,
			Name:      "External Plugin Host & Tools",
			NameZh:    "外部扩展插件宿主与工具",
			Sub:       "Runs OpenCode/Magpie-compatible JS/ESM tool plugins, tool-call middleware hooks, and sandboxed Web UI pages.",
			SubZh:     "运行兼容 Magpie/OpenCode 的 JS/ESM 扩展工具插件、调用拦截中间件与沙箱自定义页面。",
			SetAt:     "plugins",
			Parts:     []pluginrt.Part{{Slot: "mcp.endpoint", Key: "/mcp/plugins/tools"}},
			Settings:  pluginHostSettings{ToolTimeoutSec: 600},
			InUse: func() (int, error) {
				if s.Plugins != nil {
					return s.Plugins.ActiveCount(), nil
				}
				return 0, nil
			},
			Apply: func(ctx *pluginrt.Ctx) error {
				s.pluginHostGate.Store(true)
				if sec, ok := ctx.Config["toolTimeoutSec"].(int64); ok && sec >= 5 {
					plugin.ToolTimeout = time.Duration(sec) * time.Second
				}
				ctx.OnDispose(func() {
					s.pluginHostGate.Store(false)
					if s.Plugins != nil {
						s.Plugins.StopHost()
					}
				})
				return nil
			},
		},
		{
			ID:        "skydive",
			API:       "^1",
			Requires:  []string{"config", "registry", "ui"},
			Provides:  []string{"skydive"},
			Essential: false,
			Name:      "Skydive Desktop Subsystem",
			NameZh:    "Skydive 桌面感知与安全子系统",
			Sub:       "Powers `computer` with multi-display thumbnail strip, visual stillness detection, transparent screen ink, human-takeover yield, voiceprint guard, and emergency circuit breaker.",
			SubZh:     "赋能 `computer` 工具的多屏缩略条、静止帧检测、透明屏幕墨迹、物理键鼠接管礼让、本地声纹锁与桌面紧急熔断子系统。",
			SetAt:     "skydive",
			Parts:     []pluginrt.Part{{Slot: "nav.sec", Key: "skydive"}, {Slot: "mcp.tool", Key: "skydive"}},
			InUse: func() (int, error) {
				if s.Skydive != nil && s.Skydive.IsActive() {
					return 1, nil
				}
				if strings.TrimSpace(s.Config.State().SkydiveModel) != "" {
					return 1, nil
				}
				return 0, nil
			},
			Leave: func() error {
				if s.Skydive != nil {
					s.Skydive.Close()
				}
				return nil
			},
			Apply: func(ctx *pluginrt.Ctx) error {
				ctx.OnDispose(func() {
					if s.Skydive != nil {
						s.Skydive.Close()
					}
				})
				return nil
			},
		},
		{
			ID:        "shares",
			API:       "^1",
			Requires:  []string{"config", "server", "ui"},
			Provides:  []string{"shares"},
			Essential: false,
			Name:      "Temporary File Share Links",
			NameZh:    "临时文件直链分享",
			Sub:       "Exposes expiring token-guarded `/f/<token>/<file>` HTTP download and upload transfer links.",
			SubZh:     "提供带过期时间与令牌保护的 `/f/<token>/<file>` 临时文件直链传输能力。",
			SetAt:     "files",
			Parts:     []pluginrt.Part{{Slot: "nav.sec", Key: "files"}},
		},
	}
}

func (s *Server) discoverPluginSkills() []plugin.ToolSkill {
	st := s.Config.State()
	_, skills := core.DiscoverSkills(st)
	out := make([]plugin.ToolSkill, 0, len(skills))
	for _, sk := range skills {
		if sk.Disabled || strings.HasPrefix(sk.Path, core.BundledSkillPathPrefix) {
			continue
		}
		out = append(out, plugin.ToolSkill{
			Name:        sk.Name,
			Description: sk.Description,
			Source:      sk.Source,
			File:        sk.Path,
		})
	}
	return out
}

func (s *Server) readPluginPageScope(scope string, _ map[string]any) (any, error) {
	st := s.Config.State()
	switch scope {
	case "status:summary":
		return map[string]any{
			"serverName":     st.ServerName,
			"version":        st.Version,
			"platform":       st.Platform,
			"connectionMode": st.ConnectionMode,
			"port":           st.Port,
		}, nil
	case "audit:summary", "usage:summary":
		stats := s.Audit.Stats()
		return map[string]any{
			"totalCalls":  stats.TotalCalls,
			"okCalls":     stats.OKCalls,
			"failedCalls": stats.FailedCalls,
			"byTool":      stats.ByTool,
		}, nil
	case "tools:list":
		descs := s.Registry.DescriptorsFor(core.AuthContext{Kind: "local"})
		names := make([]map[string]any, 0, len(descs))
		for _, d := range descs {
			names = append(names, map[string]any{
				"name":        d["name"],
				"description": d["description"],
			})
		}
		return map[string]any{"tools": names}, nil
	case "engines:list", "providers:list":
		avail := agents.DetectEngines(nil)
		return map[string]any{"engines": avail}, nil
	default:
		return map[string]any{}, nil
	}
}
