package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/rollback"
	"deployfix/src/internal/store"
)

type SessionRollbackDeps struct {
	// Sessions 会话库（`store.Get` 给出 `project_root` / `deploy_method`）。
	Sessions   *store.Store
	SessionDir func(sessionID string) string
	Running    func(sessionID string) bool
	// Perform 真跑一次回滚，返回过程行（生产 = `rollback.Perform`）。
	Perform func(sessionDir string, projectRoot string, deployMethod string) ([]string, error)
	Plan    func(sessionDir string, projectRoot string, deployMethod string) (rollback.Preview, error)
	Verify  func(sessionDir string, projectRoot string, deployMethod string) (rollback.Check, error)
	Health  func(targets []rollback.Target) rollback.StoppedProbe
	Serving func(targets []rollback.Target) rollback.ServingProbe
}

func SessionRollbackCheck(deps SessionRollbackDeps, sessionID string) (any, error) {
	record, projectRoot, deployMethod, err := rollbackTarget(deps, sessionID)
	if err != nil {
		return nil, err
	}
	fields := []pyjson.Field{
		pyjson.F("session_id", sessionID),
		pyjson.F("ok", true),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", deployMethod),
	}
	if deps.Health != nil {
		fields = append(fields, pyjson.F("probe", probeObject(deps.Health(recordProbeTargets(record)))))
	}
	return pyjson.NewObjectFrom(fields...), nil
}

func SessionRollback(deps SessionRollbackDeps, sessionID string) (any, error) {
	record, projectRoot, deployMethod, err := rollbackTarget(deps, sessionID)
	if err != nil {
		return nil, err
	}
	before := rollback.ServingProbe{}
	if deps.Serving != nil {
		before = deps.Serving(recordProbeTargets(record))
	}
	lines, err := deps.Perform(deps.SessionDir(sessionID), projectRoot, deployMethod)
	if err != nil {
		var closed agent.GatesClosedError
		if errors.As(err, &closed) {
			return nil, &HTTPError{Status: http.StatusConflict, Message: closed.Error()}
		}
		return nil, err
	}
	restored := make([]any, 0, len(lines))
	for _, line := range lines {
		restored = append(restored, line)
	}
	fields := []pyjson.Field{
		pyjson.F("session_id", sessionID),
		pyjson.F("ok", true),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", deployMethod),
		pyjson.F("lines", restored),
	}
	if deps.Serving != nil {
		fields = append(fields, pyjson.F("before", servingObject(before)))
	}
	if deps.Verify != nil {
		check, checkErr := deps.Verify(deps.SessionDir(sessionID), projectRoot, deployMethod)
		if checkErr != nil {
			check = rollback.Check{Reason: "核验没跑起来：" + checkErr.Error()}
		}
		fields = append(fields, pyjson.F("check", checkObject(check)))
	}
	if deps.Health != nil {
		fields = append(fields, pyjson.F("probe", probeObject(deps.Health(recordProbeTargets(record)))))
	}
	return pyjson.NewObjectFrom(fields...), nil
}

// checkObject 把核验结论折成保序对象（空切片给 `[]`，形状稳定）。
func checkObject(check rollback.Check) *pyjson.Object {
	lines := make([]any, 0, len(check.Lines))
	for _, line := range check.Lines {
		lines = append(lines, line)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ran", check.Ran),
		pyjson.F("ok", check.OK),
		pyjson.F("lines", lines),
		pyjson.F("reason", check.Reason),
	)
}

func servingObject(probe rollback.ServingProbe) *pyjson.Object {
	lines := make([]any, 0, len(probe.Lines))
	for _, line := range probe.Lines {
		lines = append(lines, line)
	}
	ports := make([]any, 0, len(probe.Ports))
	for _, port := range probe.Ports {
		ports = append(ports, port)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ran", probe.Ran),
		pyjson.F("ok", probe.OK),
		pyjson.F("serving", probe.Serving),
		pyjson.F("listening", probe.Listening),
		pyjson.F("lines", lines),
		pyjson.F("reason", probe.Reason),
		pyjson.F("ports", ports),
	)
}

func rollbackTarget(deps SessionRollbackDeps, sessionID string) (*pyjson.Object, string, string, error) {
	if deps.Sessions == nil {
		return nil, "", "", &HTTPError{Status: http.StatusInternalServerError,
			Message: "回滚需要会话库，但这一份装配没有接上（引擎装配不全）"}
	}
	record, err := deps.Sessions.Get(sessionID)
	if err != nil {
		return nil, "", "", err
	}
	if record == nil {
		return nil, "", "", &HTTPError{Status: http.StatusNotFound, Message: "会话不存在：" + sessionID}
	}
	if deps.Running != nil && deps.Running(sessionID) {
		return nil, "", "", &HTTPError{Status: http.StatusConflict,
			Message: "会话 " + sessionID + " 还在这台引擎里跑 —— 先停下或等它结束再回滚" +
				"（跑到一半回滚会和它正在写的文件打架，两边都会不对）"}
	}
	projectRoot := recordText(record, "project_root")
	if projectRoot == "" {
		return nil, "", "", &HTTPError{Status: http.StatusBadRequest,
			Message: "这次会话还没有项目根（可能还没走到「识别项目」那一步）—— 没有可回滚的改动"}
	}
	return record, projectRoot, recordText(record, "deploy_method"), nil
}

func recordProbePorts(record *pyjson.Object) []int {
	if record == nil {
		return nil
	}
	value, present := record.Get("facts")
	if !present {
		return nil
	}
	facts, ok := value.(*pyjson.Object)
	if !ok || facts == nil {
		return nil
	}
	value, present = facts.Get("health_ports")
	if !present {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(items))
	for _, item := range items {
		if port, ok := pyIntValue(item); ok {
			out = append(out, port)
		}
	}
	return out
}

func recordProbeTargets(record *pyjson.Object) []rollback.Target {
	if record == nil {
		return nil
	}
	value, present := record.Get("facts")
	if !present {
		return nil
	}
	facts, ok := value.(*pyjson.Object)
	if !ok || facts == nil {
		return nil
	}
	if value, present = facts.Get("health_targets"); present {
		if items, ok := value.([]any); ok {
			out := make([]rollback.Target, 0, len(items))
			for _, item := range items {
				entry, ok := item.(*pyjson.Object)
				if !ok || entry == nil {
					continue
				}
				portValue, present := entry.Get("port")
				if !present {
					continue
				}
				port, ok := pyIntValue(portValue)
				if !ok {
					continue
				}
				out = append(out, rollback.Target{
					Port:   port,
					Path:   recordText(entry, "path"),
					Origin: recordText(entry, "origin"),
				})
			}
			if len(out) > 0 {
				return withBaseline(out, facts)
			}
		}
	}
	ports := recordProbePorts(record)
	out := make([]rollback.Target, 0, len(ports))
	for _, port := range ports {
		out = append(out, rollback.Target{Port: port})
	}
	return withBaseline(out, facts)
}

func withBaseline(targets []rollback.Target, facts *pyjson.Object) []rollback.Target {
	if facts == nil {
		return targets
	}
	value, present := facts.Get("health_baseline")
	if !present {
		return targets
	}
	baseline, ok := value.(*pyjson.Object)
	if !ok || baseline == nil {
		return targets
	}
	for index := range targets {
		value, present := baseline.Get(itoa(targets[index].Port))
		if !present {
			continue
		}
		text, ok := value.(string)
		if !ok {
			continue
		}
		if text == rollback.BaselineUp || text == rollback.BaselineDown {
			targets[index].Baseline = text
		}
	}
	return targets
}

// pyIntValue 把 payload 里读出来的数字折成 int（JSON 解出来可能是 float64 / json.Number）。
func pyIntValue(value any) (int, bool) {
	switch item := value.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		return int(item), item == float64(int(item))
	case json.Number:
		parsed, err := item.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	}
	return 0, false
}

// probeObject 把端口探测结论折成保序对象（空切片给 `[]`，形状稳定）。
func probeObject(probe rollback.StoppedProbe) *pyjson.Object {
	lines := make([]any, 0, len(probe.Lines))
	for _, line := range probe.Lines {
		lines = append(lines, line)
	}
	ports := make([]any, 0, len(probe.Ports))
	for _, port := range probe.Ports {
		ports = append(ports, port)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ran", probe.Ran),
		pyjson.F("ok", probe.OK),
		pyjson.F("lines", lines),
		pyjson.F("reason", probe.Reason),
		pyjson.F("ports", ports),
	)
}

func httpProbe(url string, timeout time.Duration) (int, error) {
	client := &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Get(url)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 512))
	return response.StatusCode, nil
}

func SessionRollbackPlan(deps SessionRollbackDeps, sessionID string) (any, error) {
	_, projectRoot, deployMethod, err := rollbackTarget(deps, sessionID)
	if err != nil {
		return nil, err
	}
	preview, err := deps.Plan(deps.SessionDir(sessionID), projectRoot, deployMethod)
	if err != nil {
		return nil, err
	}
	files := make([]any, 0, len(preview.Files))
	for _, item := range preview.Files {
		files = append(files, pyjson.NewObjectFrom(
			pyjson.F("path", item.Path),
			pyjson.F("action", item.Action),
		))
	}
	command := make([]any, 0, len(preview.Service.Command))
	for _, part := range preview.Service.Command {
		command = append(command, part)
	}
	pids := make([]any, 0, len(preview.Service.PIDs))
	for _, pid := range preview.Service.PIDs {
		pids = append(pids, pid)
	}
	notes := make([]any, 0, len(preview.Notes))
	for _, note := range preview.Notes {
		notes = append(notes, note)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", sessionID),
		pyjson.F("ok", true),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", deployMethod),
		pyjson.F("gate", pyjson.NewObjectFrom(
			pyjson.F("open", preview.GateOpen),
			pyjson.F("env", preview.GateEnv),
		)),
		pyjson.F("files", files),
		pyjson.F("service", pyjson.NewObjectFrom(
			pyjson.F("kind", preview.Service.Kind),
			pyjson.F("summary", preview.Service.Summary),
			pyjson.F("command", command),
			pyjson.F("pids", pids),
		)),
		pyjson.F("notes", notes),
	), nil
}

func recordText(record *pyjson.Object, key string) string {
	value, present := record.Get(key)
	if !present {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}
