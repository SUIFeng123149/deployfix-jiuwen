// Command mcp-surface-check compares the built MCP binary's discovery and
// schema surfaces with the product tool registry.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

const expectedBusinessCount = 14

func main() {
	binary := flag.String("binary", "", "path to the deployfix-mcp binary")
	flag.Parse()
	if strings.TrimSpace(*binary) == "" {
		fail("missing --binary")
	}
	summary, err := check(*binary)
	if err != nil {
		fail(err.Error())
	}
	fmt.Println(summary)
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "mcp_surface=FAIL "+message)
	os.Exit(1)
}

func check(binary string) (string, error) {
	abs, err := filepath.Abs(binary)
	if err != nil {
		return "", err
	}
	registry := tools.DefaultRegistry()
	wantNames := registry.Names()
	if len(wantNames) != expectedBusinessCount {
		return "", fmt.Errorf("registry business tools=%d want=%d names=%v",
			len(wantNames), expectedBusinessCount, wantNames)
	}

	listNames, err := readLines(abs, "--list-names")
	if err != nil {
		return "", fmt.Errorf("--list-names: %w", err)
	}
	if err := compareNames("--list-names", listNames, wantNames); err != nil {
		return "", err
	}

	dumpLines, err := readLines(abs, "--dump-schemas")
	if err != nil {
		return "", fmt.Errorf("--dump-schemas: %w", err)
	}
	dumpTools, err := parseTools(dumpLines)
	if err != nil {
		return "", fmt.Errorf("--dump-schemas: %w", err)
	}
	if err := compareTools("--dump-schemas", dumpTools, wantNames, registry); err != nil {
		return "", err
	}

	wire, err := runWireList(abs)
	if err != nil {
		return "", fmt.Errorf("tools/list: %w", err)
	}
	wireTools, err := parseToolsResult(wire)
	if err != nil {
		return "", fmt.Errorf("tools/list: %w", err)
	}
	if err := compareTools("tools/list", wireTools, wantNames, registry); err != nil {
		return "", err
	}

	surfaces := map[string][]string{
		"--list-names":   listNames,
		"--dump-schemas": toolNames(dumpTools),
		"tools/list":     toolNames(wireTools),
	}
	for _, surface := range []string{"--list-names", "--dump-schemas", "tools/list"} {
		if err := rejectControls(surface, surfaces[surface]); err != nil {
			return "", err
		}
	}

	return fmt.Sprintf("surface=OK tools=%d order=registry schema=registry controls=0 controls_absent=%s",
		len(wantNames), strings.Join(agent.ControlToolNames, ",")), nil
}

type listedTool struct {
	name        string
	description string
	schema      string
}

func readLines(binary string, args ...string) ([]string, error) {
	output, err := exec.Command(binary, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	text := strings.ReplaceAll(string(output), "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, nil
	}
	return lines, nil
}

func runWireList(binary string) ([]byte, error) {
	cmd := exec.Command(binary)
	cmd.Stdin = strings.NewReader(
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\",\"params\":{}}\n")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	text := bytes.TrimSpace(output)
	if len(text) == 0 || bytes.Contains(text, []byte("\n")) {
		return nil, errors.New("expected exactly one JSON-RPC response frame")
	}
	return text, nil
}

func parseTools(lines []string) ([]listedTool, error) {
	out := make([]listedTool, 0, len(lines))
	for index, line := range lines {
		obj, err := pyjson.DecodeObject([]byte(line))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		tool, err := parseToolObject(obj)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		out = append(out, tool)
	}
	return out, nil
}

func parseToolsResult(payload []byte) ([]listedTool, error) {
	response, err := pyjson.DecodeObject(payload)
	if err != nil {
		return nil, err
	}
	if value, _ := response.Get("error"); value != nil {
		return nil, fmt.Errorf("JSON-RPC error: %s", compact(value))
	}
	resultValue, _ := response.Get("result")
	result, _ := resultValue.(*pyjson.Object)
	if result == nil {
		return nil, errors.New("missing result")
	}
	toolsValue, _ := result.Get("tools")
	items := pyjson.AsList(toolsValue)
	out := make([]listedTool, 0, len(items))
	for index, item := range items {
		obj, _ := item.(*pyjson.Object)
		if obj == nil {
			return nil, fmt.Errorf("tools[%d] is not an object", index)
		}
		tool, err := parseToolObject(obj)
		if err != nil {
			return nil, fmt.Errorf("tools[%d]: %w", index, err)
		}
		out = append(out, tool)
	}
	return out, nil
}

func parseToolObject(obj *pyjson.Object) (listedTool, error) {
	nameValue, _ := obj.Get("name")
	name, _ := nameValue.(string)
	descriptionValue, _ := obj.Get("description")
	description, _ := descriptionValue.(string)
	schema, present := obj.Get("inputSchema")
	if name == "" {
		return listedTool{}, errors.New("missing name")
	}
	if description == "" {
		return listedTool{}, fmt.Errorf("%s: missing description", name)
	}
	if !present {
		return listedTool{}, fmt.Errorf("%s: missing inputSchema", name)
	}
	return listedTool{name: name, description: description, schema: compact(schema)}, nil
}

func compareNames(surface string, got, want []string) error {
	if len(got) != len(want) {
		return fmt.Errorf("%s: names=%d want=%d got=%v want=%v",
			surface, len(got), len(want), got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			return fmt.Errorf("%s: name[%d]=%q want=%q", surface, index, got[index], want[index])
		}
	}
	return nil
}

func compareTools(surface string, got []listedTool, wantNames []string,
	registry *tools.ToolRegistry) error {
	if err := compareNames(surface, toolNames(got), wantNames); err != nil {
		return err
	}
	for index, name := range wantNames {
		spec, _ := registry.Get(name)
		if got[index].description != spec.Description {
			return fmt.Errorf("%s: %s description mismatch", surface, name)
		}
		wantSchema := compact(spec.Parameters)
		if got[index].schema != wantSchema {
			return fmt.Errorf("%s: %s schema mismatch got=%s want=%s",
				surface, name, got[index].schema, wantSchema)
		}
	}
	return nil
}

func toolNames(items []listedTool) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.name)
	}
	return out
}

func compact(value any) string {
	text, err := pyjson.SerializeCompact(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return text
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func rejectControls(surface string, names []string) error {
	for _, control := range agent.ControlToolNames {
		if contains(names, control) {
			return fmt.Errorf("%s exposes control tool %q", surface, control)
		}
	}
	return nil
}
