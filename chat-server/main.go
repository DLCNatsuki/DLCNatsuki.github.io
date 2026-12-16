// chat-server 是博客「留言板 / 聊天室」的 Go 后端。
//
// 功能：
//   - 任何人可用「署名 + 内容」留言（无需登录）
//   - 通过 parent_id 回复任意一条留言
//   - 数据存 JSON 文件（默认 data/messages.json），写入是原子的
//   - GET /api/stream 提供 SSE 实时推送
//   - POST /api/messages、GET /api/messages、DELETE /api/messages/{id}（需管理员 token）
//   - 按 IP 限流，防止刷屏
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxNameRunes    = 24
	maxContentRunes = 500
	maxMessages     = 20000
)

type Message struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Content   string    `json:"content"`
	ParentID  string    `json:"parent_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type dataFile struct {
	Version  int       `json:"version"`
	Messages []Message `json:"messages"`
}

type envelope struct {
	Type    string   `json:"type"`
	Message *Message `json:"message,omitempty"`
	ID      string   `json:"id,omitempty"`
}

// ---------------- 存储 ----------------

type Store struct {
	mu   sync.Mutex
	path string
	msgs []Message
	subs map[chan []byte]struct{}
}

func NewStore(path string) (*Store, error) {
	s := &Store{path: path, subs: make(map[chan []byte]struct{})}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var d dataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	s.msgs = d.Messages
	return s, nil
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(dataFile{Version: 1, Messages: s.msgs}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) List() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.msgs))
	copy(out, s.msgs)
	return out
}

func validateInput(name, content string) error {
	name = cleanText(name)
	content = cleanText(content)
	if name == "" {
		return errors.New("署名不能为空")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return fmt.Errorf("署名不能超过 %d 个字符", maxNameRunes)
	}
	if content == "" {
		return errors.New("内容不能为空")
	}
	if utf8.RuneCountInString(content) > maxContentRunes {
		return fmt.Errorf("内容不能超过 %d 个字符", maxContentRunes)
	}
	return nil
}

func (s *Store) Add(name, content, parentID string) (Message, error) {
	if err := validateInput(name, content); err != nil {
		return Message{}, err
	}
	name = cleanText(name)
	content = cleanText(content)

	s.mu.Lock()
	defer s.mu.Unlock()

	if parentID != "" {
		found := false
		for _, m := range s.msgs {
			if m.ID == parentID {
				found = true
				break
			}
		}
		if !found {
			return Message{}, errors.New("要回复的留言不存在")
		}
	}
	if len(s.msgs) >= maxMessages {
		return Message{}, errors.New("留言数量已达上限，暂时无法再发表")
	}

	m := Message{
		ID:        newID(),
		Name:      name,
		Content:   content,
		ParentID:  parentID,
		CreatedAt: time.Now().UTC(),
	}
	s.msgs = append(s.msgs, m)
	if err := s.saveLocked(); err != nil {
		s.msgs = s.msgs[:len(s.msgs)-1]
		return Message{}, errors.New("保存失败，请稍后再试")
	}
	s.broadcastLocked(envelope{Type: "message", Message: &m})
	return m, nil
}

func (s *Store) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, m := range s.msgs {
		if m.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	removed := s.msgs[idx]
	s.msgs = append(s.msgs[:idx], s.msgs[idx+1:]...)
	if err := s.saveLocked(); err != nil {
		// 回滚内存
		s.msgs = append(s.msgs[:idx], append([]Message{removed}, s.msgs[idx:]...)...)
		return false
	}
	s.broadcastLocked(envelope{Type: "delete", ID: id})
	return true
}

func (s *Store) Subscribe() chan []byte {
	ch := make(chan []byte, 32)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *Store) Unsubscribe(ch chan []byte) {
	s.mu.Lock()
	delete(s.subs, ch)
	s.mu.Unlock()
}

func (s *Store) broadcastLocked(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	for ch := range s.subs {
		select {
		case ch <- b:
		default: // 慢客户端丢事件，避免阻塞
		}
	}
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// cleanText 去掉多余空白和控制字符，保留换行与制表符。
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			// 丢弃控制字符
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// ---------------- 限流 ----------------

type limiter struct {
	mu          sync.Mutex
	hits        map[string][]time.Time
	window      time.Duration
	max         int
	minInterval time.Duration
	lastCleanup time.Time
}

func newLimiter(window time.Duration, max int, minInterval time.Duration) *limiter {
	return &limiter{
		hits:        make(map[string][]time.Time),
		window:      window,
		max:         max,
		minInterval: minInterval,
		lastCleanup: time.Now(),
	}
}

func (l *limiter) allow(ip string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastCleanup) > time.Hour {
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > l.window {
				delete(l.hits, k)
			}
		}
		l.lastCleanup = now
	}

	arr := l.hits[ip]
	cut := now.Add(-l.window)
	kept := arr[:0]
	for _, t := range arr {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) > 0 && now.Sub(kept[len(kept)-1]) < l.minInterval {
		l.hits[ip] = kept
		return false
	}
	if len(kept) >= l.max {
		l.hits[ip] = kept
		return false
	}
	l.hits[ip] = append(kept, now)
	return true
}

// ---------------- HTTP ----------------

type Server struct {
	store      *Store
	limiter    *limiter
	allowAll   bool
	origins    map[string]bool
	adminToken string
	trustProxy bool
}

func (sv *Server) cors(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin != "" {
		if sv.allowAll {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else if sv.origins[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
		}
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Admin-Token")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

func (sv *Server) clientIP(r *http.Request) string {
	if sv.trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i >= 0 {
				return strings.TrimSpace(xff[:i])
			}
			return strings.TrimSpace(xff)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (sv *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if sv.cors(w, r) {
		return
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case path == "/api/health" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case path == "/api/messages" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"messages": sv.store.List()})
	case path == "/api/messages" && r.Method == http.MethodPost:
		sv.handlePost(w, r)
	case strings.HasPrefix(path, "/api/messages/") && r.Method == http.MethodDelete:
		sv.handleDelete(w, r, strings.TrimPrefix(path, "/api/messages/"))
	case path == "/api/stream" && r.Method == http.MethodGet:
		sv.handleStream(w, r)
	case path == "/" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "chat-server is running. Try GET /api/messages\n")
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

func (sv *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "请使用 JSON 提交"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req struct {
		Name     string `json:"name"`
		Content  string `json:"content"`
		ParentID string `json:"parent_id"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	if err := validateInput(req.Name, req.Content); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !sv.limiter.allow(sv.clientIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "发送太频繁，请稍后再试"})
		return
	}
	m, err := sv.store.Add(req.Name, req.Content, req.ParentID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"message": m})
}

func (sv *Server) handleDelete(w http.ResponseWriter, r *http.Request, id string) {
	if sv.adminToken == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "未启用管理令牌"})
		return
	}
	token := r.Header.Get("X-Admin-Token")
	if subtle.ConstantTimeCompare([]byte(token), []byte(sv.adminToken)) != 1 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "令牌不正确"})
		return
	}
	if id == "" || !sv.store.Delete(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "留言不存在"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (sv *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "不支持流式响应"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch := sv.store.Subscribe()
	defer sv.store.Unsubscribe(ch)

	_, _ = io.WriteString(w, "retry: 3000\n: connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case b := <-ch:
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		case <-ticker.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func envOr(keys []string, def string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return def
}

func main() {
	addr := flag.String("addr", envOr([]string{"CHAT_ADDR", "PORT"}, ":8080"), "监听地址，例如 :8080")
	dataPath := flag.String("data", envOr([]string{"CHAT_DATA"}, "data/messages.json"), "留言数据 JSON 文件路径")
	origins := flag.String("origins", envOr([]string{"CHAT_ORIGINS"}, "*"), "允许的跨域来源，逗号分隔；* 表示全部")
	adminToken := flag.String("admin-token", envOr([]string{"CHAT_ADMIN_TOKEN", "ADMIN_TOKEN"}, ""), "管理员删除令牌（留空则禁用删除接口）")
	rateLimit := flag.Int("rate-limit", 20, "每个 IP 在时间窗口内最多发表多少条留言")
	rateWindow := flag.Duration("rate-window", 10*time.Minute, "限流时间窗口")
	minInterval := flag.Duration("min-interval", 2*time.Second, "两次发表之间的最短间隔")
	trustProxy := flag.Bool("trust-proxy", envOr([]string{"CHAT_TRUST_PROXY"}, "") == "1", "信任 X-Forwarded-For（放在反向代理后面时开启）")
	flag.Parse()

	if *addr != "" && !strings.Contains(*addr, ":") {
		*addr = ":" + *addr
	}

	store, err := NewStore(*dataPath)
	if err != nil {
		log.Fatalf("加载数据失败: %v", err)
	}

	sv := &Server{
		store:      store,
		limiter:    newLimiter(*rateWindow, *rateLimit, *minInterval),
		origins:    make(map[string]bool),
		adminToken: *adminToken,
		trustProxy: *trustProxy,
	}
	originList := strings.Split(*origins, ",")
	for _, o := range originList {
		o = strings.TrimSpace(o)
		if o == "*" {
			sv.allowAll = true
		} else if o != "" {
			sv.origins[o] = true
		}
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           logRequests(sv),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("chat-server 启动：http://localhost%s  数据文件：%s", *addr, *dataPath)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP 服务退出: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Println("正在关闭…")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
		}
	})
}
