// Package server 提供本地 HTTP + SSE 接口，并托管单页界面。
package server

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"denia/internal/agent"
	"denia/internal/config"
	"denia/internal/host"
	"denia/internal/llm"
	"denia/internal/store"
	"denia/internal/tools"
)

//go:embed web/*
var webAssets embed.FS

// Options 是 Server 的构造参数。
type Options struct {
	Provider   llm.Provider
	Host       host.Host
	Model      string
	ExtraTools func(r *tools.Registry) error // 例如注册 MCP 工具
	ShotDirs   []string                      // 允许通过 /api/shot 读取的截图目录
	Store      *store.Store                  // 会话持久化（可为 nil）

	// 前端改模型配置所需（为空则禁用配置面板的保存能力）
	ConfigPath    string
	Config        config.Config
	BuildProvider func(c config.Config) (llm.Provider, error)
}

// Server 是本地服务。
type Server struct {
	opt Options

	mu        sync.Mutex
	sessions  map[string]*session
	toolNames []string

	pmu      sync.RWMutex
	provider llm.Provider
	cfg      config.Config
}

type session struct {
	id    string
	mu    sync.Mutex
	msgs  []llm.Message
	tools *tools.Registry
}

func New(opt Options) *Server {
	s := &Server{opt: opt, provider: opt.Provider, cfg: opt.Config, sessions: map[string]*session{}}
	// 提前建一个探测用的注册表，用于 /api/info 展示工具清单。
	probe := s.newRegistry()
	if probe != nil {
		s.toolNames = probe.Names()
	}
	return s
}

func (s *Server) currentProvider() llm.Provider {
	s.pmu.RLock()
	defer s.pmu.RUnlock()
	return s.provider
}

// SetProvider 热切换模型（前端保存配置后调用）。
func (s *Server) SetProvider(p llm.Provider) {
	s.pmu.Lock()
	s.provider = p
	s.pmu.Unlock()
}

func (s *Server) newRegistry() *tools.Registry {
	r := tools.NewRegistry()
	computer := tools.NewComputer(s.opt.Host)
	if err := computer.Register(r); err != nil {
		log.Printf("register computer tools: %v", err)
		return r
	}
	if s.opt.ExtraTools != nil {
		if err := s.opt.ExtraTools(r); err != nil {
			log.Printf("register extra tools: %v", err)
		}
	}
	return r
}

func (s *Server) session(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		id = "default"
	}
	if sess, ok := s.sessions[id]; ok {
		return sess
	}
	sess := &session{id: id, tools: s.newRegistry()}
	if s.opt.Store != nil {
		if msgs, err := s.opt.Store.Load(id); err == nil {
			sess.msgs = msgs
		} else {
			log.Printf("load session %s: %v", id, err)
		}
	}
	s.sessions[id] = sess
	return sess
}

// Handler 返回带路由的 http.Handler。
func (s *Server) Handler() http.Handler {
	static, err := fs.Sub(webAssets, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()

	mux.HandleFunc("/api/info", s.handleInfo)
	mux.HandleFunc("/api/chat", s.handleChat)
	mux.HandleFunc("/api/reset", s.handleReset)
	mux.HandleFunc("/api/shot", s.handleShot)
	mux.HandleFunc("/api/history", s.handleHistory)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/config/test", s.handleConfigTest)
	mux.Handle("/", http.FileServer(http.FS(static)))
	return mux
}

func (s *Server) handleInfo(w http.ResponseWriter, _ *http.Request) {
	provider := ""
	if p := s.currentProvider(); p != nil {
		provider = p.Name()
	}
	hostName := ""
	if s.opt.Host != nil {
		hostName = s.opt.Host.Name()
	}
	s.pmu.RLock()
	model := s.cfg.Model
	s.pmu.RUnlock()
	if model == "" {
		model = s.opt.Model
	}

	writeJSON(w, map[string]any{
		"provider": provider,
		"model":    model,
		"host":     hostName,
		"tools":    s.toolNames,
	})
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Session == "" {
		req.Session = "default"
	}
	s.mu.Lock()
	delete(s.sessions, req.Session)
	s.mu.Unlock()
	if s.opt.Store != nil {
		_ = s.opt.Store.Delete(req.Session)
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Text    string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if req.Text == "" {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}

	sess := s.session(req.Session)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)

	send := func(ev agent.Event) {
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	ag := agent.New(s.currentProvider(), sess.tools)

	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err := ag.Run(r.Context(), &sess.msgs, req.Text, send); err != nil {
		log.Printf("agent run: %v", err)
	}
	if s.opt.Store != nil {
		if err := s.opt.Store.Save(sess.id, sess.msgs); err != nil {
			log.Printf("save session %s: %v", sess.id, err)
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// handleShot 只读地回放截图，严格限制在配置的目录内，避免变成任意文件读取。
func (s *Server) handleShot(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	allowed := false
	for _, dir := range s.opt.ShotDirs {
		d, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(d, abs)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			allowed = true
			break
		}
	}
	if !allowed {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".png", ".jpg", ".jpeg":
	default:
		http.Error(w, "unsupported", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, abs)
}

// handleHistory 返回某个会话的历史消息，供页面刷新后恢复。
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("session")
	if id == "" {
		id = "default"
	}
	var msgs []llm.Message
	s.mu.Lock()
	if sess, ok := s.sessions[id]; ok {
		sess.mu.Lock()
		msgs = append([]llm.Message(nil), sess.msgs...)
		sess.mu.Unlock()
	}
	s.mu.Unlock()
	if msgs == nil && s.opt.Store != nil {
		msgs, _ = s.opt.Store.Load(id)
	}

	type item struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	out := make([]item, 0, len(msgs))
	for _, m := range msgs {
		if m.Content == "" || m.Role == llm.RoleTool || m.Role == llm.RoleSystem {
			continue
		}
		if strings.HasPrefix(m.Content, "（这是上一步观察到的窗口截图") {
			continue // 内部注入的图片提示不展示
		}
		out = append(out, item{Role: string(m.Role), Content: m.Content})
	}
	writeJSON(w, map[string]any{"session": id, "messages": out})
}

/* ---------- 模型配置：前端读写 ---------- */

func maskKey(k string) string {
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "…" + k[len(k)-4:]
}

func (s *Server) configView() map[string]any {
	s.pmu.RLock()
	cfg := s.cfg
	p := s.provider
	s.pmu.RUnlock()

	name := ""
	if p != nil {
		name = p.Name()
	}
	hostName := ""
	if s.opt.Host != nil {
		hostName = s.opt.Host.Name()
	}
	return map[string]any{
		"base_url":    cfg.BaseURL,
		"model":       cfg.Model,
		"has_key":     cfg.APIKey != "",
		"key_hint":    maskKey(cfg.APIKey),
		"provider":    name,
		"host":        hostName,
		"config_path": s.opt.ConfigPath,
		"can_edit":    s.opt.ConfigPath != "" && s.opt.BuildProvider != nil,
	}
}

type configPayload struct {
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	APIKey  string `json:"api_key"` // 留空表示"沿用已保存的 key"
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.configView())

	case http.MethodPost:
		if s.opt.ConfigPath == "" || s.opt.BuildProvider == nil {
			http.Error(w, "启动时没有配置文件路径，无法保存（用 -config 指定）", http.StatusBadRequest)
			return
		}
		var req configPayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}

		// 以磁盘上的配置为基准，只改模型相关字段，
		// 避免把 -addr / -host 这类一次性运行时参数写进配置文件。
		disk, _, err := config.Load(s.opt.ConfigPath)
		if err != nil {
			http.Error(w, "读取配置失败: "+err.Error(), http.StatusInternalServerError)
			return
		}

		if v := strings.TrimSpace(req.BaseURL); v != "" {
			if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
				http.Error(w, "base_url 必须以 http:// 或 https:// 开头", http.StatusBadRequest)
				return
			}
			disk.BaseURL = strings.TrimRight(v, "/")
		}
		if v := strings.TrimSpace(req.Model); v != "" {
			disk.Model = v
		}
		if v := strings.TrimSpace(req.APIKey); v != "" {
			disk.APIKey = v
		}

		// 先构建 provider，成功再落盘，避免写坏配置
		provider, err := s.opt.BuildProvider(disk)
		if err != nil {
			http.Error(w, "模型配置不可用: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := config.Save(s.opt.ConfigPath, disk); err != nil {
			http.Error(w, "保存失败: "+err.Error(), http.StatusInternalServerError)
			return
		}

		s.pmu.Lock()
		s.cfg.BaseURL, s.cfg.Model, s.cfg.APIKey = disk.BaseURL, disk.Model, disk.APIKey
		s.provider = provider
		s.pmu.Unlock()

		log.Printf("模型配置已更新：%s @ %s", disk.Model, disk.BaseURL)
		writeJSON(w, s.configView())

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleConfigTest 用当前表单值发一次最小请求，验证 key/模型是否可用。
func (s *Server) handleConfigTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.opt.BuildProvider == nil {
		http.Error(w, "不支持测试", http.StatusBadRequest)
		return
	}
	var req configPayload
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	s.pmu.RLock()
	cfg := s.cfg
	s.pmu.RUnlock()

	if v := strings.TrimSpace(req.BaseURL); v != "" {
		cfg.BaseURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(req.Model); v != "" {
		cfg.Model = v
	}
	if v := strings.TrimSpace(req.APIKey); v != "" {
		cfg.APIKey = v
	}
	if cfg.APIKey == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "还没有 API Key"})
		return
	}
	if cfg.Model == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "还没有模型名"})
		return
	}

	provider, err := s.opt.BuildProvider(cfg)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	started := time.Now()
	reply, err := provider.Chat(ctx, []llm.Message{{Role: llm.RoleUser, Content: "只回复两个字：收到"}}, nil, nil)
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "latency_ms": elapsed})
		return
	}
	text := strings.TrimSpace(reply.Content)
	if len([]rune(text)) > 40 {
		text = string([]rune(text)[:40]) + "…"
	}
	writeJSON(w, map[string]any{"ok": true, "latency_ms": elapsed, "reply": text})
}
