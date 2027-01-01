package web

import (
	"net/url"
	"os"
	"strings"
	"sync"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

const AccessPointsFile = "access_points.json"

var frontendPorts = map[int]bool{80: true, 8080: true, 8000: true, 3000: true, 4173: true, 5173: true, 8081: true}

const accessRoleBackend = "backend"

func hostReachableURL(rawURL string) (int, bool) {
	text := strings.TrimSpace(rawURL)
	if text == "" {
		return 0, false
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Host == "" {
		return 0, false
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "127.0.0.1", "localhost", "0.0.0.0", "::1", "[::1]":
	default:
		if !strings.HasSuffix(host, ".localhost") {
			return 0, false
		}
	}
	port := 0
	if text := parsed.Port(); text != "" {
		port = pyIntOrZero(text)
	}
	if port == 0 {
		if parsed.Scheme == "https" {
			port = 443
		} else {
			port = 80
		}
	}
	if port <= 0 {
		return 0, false
	}
	return port, true
}

type portCollector struct {
	mu          sync.Mutex
	ports       []int // 保序去重（首次成功出现的顺序）
	labels      map[int]string
	schemes     map[int]string
	sandbox     map[int]string
	sandboxBase string
	roles       map[int]string
	method      string // 部署形态（`kind` 的兜底值）
}

func (c *portCollector) portsSnapshot() []int {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.ports) == 0 {
		return nil
	}
	out := make([]int, len(c.ports))
	copy(out, c.ports)
	return out
}

func (s *LiveSession) PortSnapshot() []int { return s.portCollector().portsSnapshot() }

// ObservedPoint is one authoritative port observation surfaced by the
// runtime. Scheme is explicit so HTTPS observations are not downgraded by the
// static seed heuristic.
type ObservedPoint struct {
	Port       int
	Scheme     string
	Sandboxed  bool
	PreviewURL string
}

func (s *LiveSession) RetainObservedPorts(ports []int) {
	points := make([]ObservedPoint, 0, len(ports))
	for _, port := range ports {
		points = append(points, ObservedPoint{Port: port})
	}
	s.RetainObservedPoints(points)
}

func sandboxPreviewURL(port int) string {
	return sandboxPreviewURLFor(port, os.Getenv("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL"))
}

func sandboxPreviewURLFor(port int, base string) string {
	if !validPort(port) {
		return ""
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return ""
	}
	published := parsed.Port()
	if published == "" {
		if parsed.Scheme == "https" {
			published = "443"
		} else {
			published = "80"
		}
	}
	return "http://" + itoa(port) + "-app.localhost:" + published + "/"
}

func publishedSandboxBase(preview string) string {
	parsed, err := url.Parse(strings.TrimSpace(preview))
	if err != nil || parsed.Host == "" {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".localhost") {
		return ""
	}
	if parsed.Port() == "" {
		return ""
	}
	return parsed.Scheme + "://127.0.0.1:" + parsed.Port()
}

func (c *portCollector) MarkSandboxPorts(ports []int) {
	if c == nil || len(ports) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sandbox == nil {
		c.sandbox = map[int]string{}
	}
	for _, port := range ports {
		if link := sandboxPreviewURL(port); link != "" {
			c.sandbox[port] = link
		}
	}
}

func (c *portCollector) markSandboxPortsFromPreview(preview string) {
	base := publishedSandboxBase(preview)
	if c == nil || base == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sandboxBase == "" {
		c.sandboxBase = base
	}
}

func (s *LiveSession) MarkSandboxPorts(ports []int) {
	if c := s.portCollector(); c != nil {
		c.MarkSandboxPorts(ports)
	}
}

// RetainObservedPoints is the scheme-preserving variant used by Jiuwen.
func (s *LiveSession) RetainObservedPoints(points []ObservedPoint) {
	c := s.portCollector()
	if c == nil {
		return
	}
	ports := make([]int, 0, len(points))
	for _, point := range points {
		ports = append(ports, point.Port)
	}
	keep := map[int]bool{}
	ordered := make([]int, 0, len(ports))
	for _, port := range ports {
		if validPort(port) && !keep[port] {
			keep[port] = true
			ordered = append(ordered, port)
		}
	}
	if len(ordered) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ports = ordered
	if c.schemes == nil {
		c.schemes = map[int]string{}
	}
	for port := range c.schemes {
		if !keep[port] {
			delete(c.schemes, port)
		}
	}
	for port := range c.sandbox {
		if !keep[port] {
			delete(c.sandbox, port)
		}
	}
	for _, point := range points {
		if point.Scheme != "" {
			c.schemes[point.Port] = point.Scheme
		}
		if point.Sandboxed {
			if c.sandbox == nil {
				c.sandbox = map[int]string{}
			}
			link := point.PreviewURL
			if base := publishedSandboxBase(link); base != "" && c.sandboxBase == "" {
				c.sandboxBase = base
			}
			if link == "" {
				link = sandboxPreviewURLFor(point.Port, c.sandboxBase)
			}
			if link != "" {
				c.sandbox[point.Port] = link
			}
		}
	}
	for port := range c.labels {
		if !keep[port] {
			delete(c.labels, port)
		}
	}
	for port := range c.roles {
		if !keep[port] {
			delete(c.roles, port)
		}
	}
}

func (s *LiveSession) MergeObservedPorts(ports []int) {
	c := s.portCollector()
	if c == nil {
		return
	}
	seen := map[int]bool{}
	ordered := []int{}
	for _, port := range ports {
		if validPort(port) && !seen[port] {
			seen[port] = true
			ordered = append(ordered, port)
		}
	}
	if len(ordered) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ports = ordered
	for port := range c.labels {
		if !seen[port] {
			delete(c.labels, port)
		}
	}
	for port := range c.schemes {
		if !seen[port] {
			delete(c.schemes, port)
		}
	}
	for port := range c.roles {
		if !seen[port] {
			delete(c.roles, port)
		}
	}
	for port := range c.sandbox {
		if !seen[port] {
			delete(c.sandbox, port)
		}
	}
}

func validPort(port int) bool { return port > 0 && port <= 65535 }

func (c *portCollector) seedWith(points []accessPointCandidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.labels == nil {
		c.labels = map[int]string{}
	}
	if c.schemes == nil {
		c.schemes = map[int]string{}
	}
	if c.roles == nil {
		c.roles = map[int]string{}
	}
	for _, point := range points {
		if !validPort(point.port) {
			continue
		}
		if point.label != "" {
			if _, seen := c.labels[point.port]; !seen {
				c.labels[point.port] = point.label
			}
		}
		if point.scheme != "" {
			if _, seen := c.schemes[point.port]; !seen {
				c.schemes[point.port] = point.scheme
			}
		}
		if point.role != "" {
			if _, seen := c.roles[point.port]; !seen {
				c.roles[point.port] = point.role
			}
		}
		if c.seen(point.port) {
			continue
		}
		c.ports = append(c.ports, point.port)
	}
}

// seen 端口是不是已经在集合里（调用方持锁）。
func (c *portCollector) seen(port int) bool {
	for _, item := range c.ports {
		if item == port {
			return true
		}
	}
	return false
}

// accessPointCandidate 是采集器里的一条候选（`access_points` 元素的原料）。
type accessPointCandidate struct {
	label       string
	port        int
	scheme      string
	role        string
	explicitURL string
}

func (c *portCollector) observe(name string, args *pyjson.Object, result tools.ToolResult) {
	if c == nil || !result.OK || args == nil {
		return
	}
	switch name {
	case "wait_service_ready":
		port, _ := args.Get("port")
		c.seedWith([]accessPointCandidate{{port: pyIntOrZero(port)}})
	case "http_probe":
		raw, _ := args.Get("url")
		if port, ok := hostReachableURL(pyStrOr(raw)); ok {
			c.seedWith([]accessPointCandidate{{port: port}})
		}
	}
}

func portsOf(points []any) []accessPointCandidate {
	out := make([]accessPointCandidate, 0, len(points))
	for _, entry := range points {
		object, ok := entry.(*pyjson.Object)
		if !ok {
			continue
		}
		raw, _ := object.Get("port")
		port := pyIntOrZero(raw)
		if port <= 0 {
			continue
		}
		scheme := ""
		if parsed, err := url.Parse(pyStrOr(objectField(object, "url"))); err == nil {
			scheme = parsed.Scheme
		}
		out = append(out, accessPointCandidate{
			label: pyStrOr(objectField(object, "label")), port: port, scheme: scheme})
	}
	return out
}

func (c *portCollector) schemeForPort(port int) string {
	if scheme := c.schemes[port]; scheme != "" {
		return scheme
	}
	if port == 443 || port == 8443 {
		return "https"
	}
	return "http"
}

func kindForAccessPoint(port int, label string, role string) string {
	if role == accessRoleBackend {
		return "api"
	}
	if IsInfraServiceName(label) {
		return "infra"
	}
	if frontendPorts[port] {
		return "frontend"
	}
	return "api"
}

func kindFromSidecar(raw string, port int, label string) string {
	switch raw {
	case "frontend", "api", "infra":
		return raw
	}
	return kindForAccessPoint(port, label, "")
}

func IsInfraServiceName(label string) bool { return intake.IsInfraService(label) }

func (s *LiveSession) accessPointsFor() []any {
	collector := s.portCollector()
	if collector == nil {
		return nil
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	out := make([]any, 0, len(collector.ports))
	for _, port := range collector.ports {
		label := collector.labels[port]
		scheme := collector.schemeForPort(port)
		link := scheme + "://localhost:" + itoa(port)
		if preview := collector.sandbox[port]; preview != "" {
			link = preview
		} else if collector.sandboxBase != "" {
			if preview := sandboxPreviewURLFor(port, collector.sandboxBase); preview != "" {
				link = preview
			}
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("label", label),
			pyjson.F("port", port),
			pyjson.F("url", link),
			pyjson.F("kind", kindForAccessPoint(port, label, collector.roles[port])),
		))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *LiveSession) accessPointsOrNil() []any {
	if points := s.accessPointsFor(); len(points) > 0 {
		return points
	}
	return nil
}

func (s *LiveSession) seedAccessPoints(profile *models.ProjectProfile, sessionDir string,
	writeFile func(path string, text string) error) {
	_ = writeFile
	if profile == nil {
		return
	}
	points := portsOf(intake.AccessPoints(profile))
	s.ensurePortCollector(profile.DeployMethod, points)
}

func (s *LiveSession) seedBackendTargets(root string, intakeOps intake.Deps) {
	if s == nil || root == "" {
		return
	}
	points := []accessPointCandidate{}
	for _, target := range intakeOps.ProxyTargets(root) {
		if target.Port <= 0 {
			continue
		}
		points = append(points, accessPointCandidate{port: target.Port, role: accessRoleBackend})
	}
	if len(points) == 0 {
		return
	}
	s.ensurePortCollector("", points)
}

func (s *LiveSession) publishAccessPointsSidecar(sessionDir string,
	writeFile func(path string, text string) error) {
	if sessionDir == "" {
		return
	}
	if writeFile == nil {
		writeFile = osWriteFile
	}
	published := s.accessPointsOrNil()
	if published == nil {
		return
	}
	if text := sidecarText(published); text != "" {
		_ = writeFile(hostpath.Concat(sessionDir, AccessPointsFile), text)
	}
}

// endpointOf 把一条候选折成 `{label,port,url,kind}`（`access_points` 元素形状）。
func endpointOf(candidate accessPointCandidate, kind string) any {
	link := candidate.scheme + "://localhost:" + itoa(candidate.port)
	if candidate.explicitURL != "" {
		link = candidate.explicitURL
	}
	return pyjson.NewObjectFrom(
		pyjson.F("label", candidate.label),
		pyjson.F("port", candidate.port),
		pyjson.F("url", link),
		pyjson.F("kind", kind),
	)
}

func endpointsFromAccessPoints(points []any, backend map[int]bool) []any {
	out := []any{}
	for _, entry := range points {
		object, ok := entry.(*pyjson.Object)
		if !ok {
			continue
		}
		port := pyIntOrZero(objectField(object, "port"))
		if !validPort(port) {
			continue
		}
		parsed, err := url.Parse(pyStrOr(objectField(object, "url")))
		if err != nil || parsed.Host == "" {
			continue
		}
		if _, reachable := hostReachableURL(parsed.String()); !reachable {
			continue
		}
		label := pyStrOr(objectField(object, "label"))
		kind := kindFromSidecar(pyStrOr(objectField(object, "kind")), port, label)
		if backend[port] {
			kind = "api"
		}
		candidate := accessPointCandidate{label: label, port: port, scheme: parsed.Scheme}
		if strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".localhost") {
			candidate.explicitURL = parsed.String()
		}
		out = append(out, endpointOf(candidate, kind))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func deployedRowEndpoints(home string, row map[string]any) []any {
	return deployedRowEndpointsWith(home, row, nil)
}

// deployedRowEndpointsWith 是带"后端端口纠正表"的那一版（`backend` 可为 nil）。
func deployedRowEndpointsWith(home string, row map[string]any, backend map[int]bool) []any {
	sessionDir := deployedSessionDir(home, row)
	if sessionDir == "" {
		return nil
	}
	raw, err := os.ReadFile(hostpath.Concat(sessionDir, AccessPointsFile))
	if err != nil {
		return nil
	}
	parsed, err := pyjson.Decode(raw)
	if err != nil {
		return nil
	}
	items, ok := parsed.([]any)
	if !ok {
		return nil
	}
	return endpointsFromAccessPoints(items, backend)
}

func backendPortsOf(intakeOps intake.Deps, root string) map[int]bool {
	if root == "" || intakeOps.DetectFS == nil {
		return nil
	}
	out := map[int]bool{}
	for _, target := range intakeOps.ProxyTargets(root) {
		if target.Port > 0 {
			out[target.Port] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func deployedSessionDir(home string, row map[string]any) string {
	if row == nil {
		return ""
	}
	if id := pyStrOr(row["session_id"]); id != "" {
		return hostpath.Concat(hostpath.Concat(home, "sessions"), id)
	}
	return sessionDirFromLogHint(home, pyStrOr(row["log_hint"]))
}

func sessionDirFromLogHint(home, hint string) string {
	if strings.TrimSpace(hint) == "" {
		return ""
	}
	cleaned := strings.TrimRight(strings.ReplaceAll(hint, "\\", "/"), "/")
	if !strings.HasSuffix(cleaned, "/logs") {
		return ""
	}
	sessionDir := strings.TrimSuffix(cleaned, "/logs")
	const defaultHome = "~/.deployfix"
	if sessionDir == defaultHome {
		return ""
	}
	if strings.HasPrefix(sessionDir, defaultHome+"/") {
		rest := strings.TrimPrefix(sessionDir, defaultHome+"/")
		if isAbsolutePath(rest) {
			return rest
		}
		return hostpath.Concat(home, rest)
	}
	return sessionDir
}

func isAbsolutePath(path string) bool {
	if strings.HasPrefix(path, "/") {
		return true
	}
	if len(path) >= 2 && path[1] == ':' {
		letter := path[0]
		return (letter >= 'a' && letter <= 'z') || (letter >= 'A' && letter <= 'Z')
	}
	return false
}

func sidecarText(value any) string {
	text, err := pyjson.Indent(value, "  ")
	if err != nil {
		return ""
	}
	return text
}
