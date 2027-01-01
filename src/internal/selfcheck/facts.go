package selfcheck

import (
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func ProbeOllama(d Deps, baseURL string, timeoutSeconds float64) (int, string) {
	return d.ProbeLLM(strings.TrimRight(baseURL, "/")+"/models", timeoutSeconds)
}

func ComposeFacts(d Deps, composePath string) ([]int, []string) {
	ports := []int{}
	images := []string{}
	if composePath == "" {
		return ports, images
	}
	if !d.FS.IsFile(composePath) {
		return ports, images
	}
	text, err := d.FS.ReadText(composePath)
	if err != nil {
		return ports, images
	}
	loaded, err := d.LoadYAML(text)
	if err != nil {
		return ports, images
	}
	data := loaded
	if isFalsy(data) {
		data = nil
	}
	root, ok := data.(*pyjson.Object)
	if !ok {
		return ports, images
	}
	servicesValue, _ := root.Get("services")
	if isFalsy(servicesValue) {
		servicesValue = nil
	}
	services, ok := servicesValue.(*pyjson.Object)
	if !ok {
		return ports, images
	}
	for _, field := range services.Fields() {
		service, ok := field.Value.(*pyjson.Object)
		if !ok {
			continue
		}
		if image, present := service.Get("image"); present && !isFalsy(image) {
			images = append(images, pyStr(image))
		}
		entriesValue, _ := service.Get("ports")
		if isFalsy(entriesValue) {
			continue
		}
		entries, ok := entriesValue.([]any)
		if !ok {
			continue
		}
		for _, entry := range entries {
			var host any
			if mapping, isMapping := entry.(*pyjson.Object); isMapping {
				if published, present := mapping.Get("published"); present {
					host = published
				}
			} else {
				parts := strings.Split(pyStr(entry), ":")
				if len(parts) >= 2 {
					host = parts[len(parts)-2]
				}
			}
			if host == nil {
				continue
			}
			text := pyStr(host)
			if !pyIsDigit(text) {
				continue
			}
			number, err := strconv.Atoi(text)
			if err != nil || slices.Contains(ports, number) {
				continue
			}
			ports = append(ports, number)
		}
	}
	return ports, images
}

func NeedsLinuxContainers(d Deps, deployMethod string, composeRequired bool,
	composePath string, images []string) bool {
	method := strings.ToLower(pyStrip(deployMethod))
	if method != "" {
		return slices.Contains(ContainerForms, method)
	}
	if composeRequired {
		return true
	}
	if composePath != "" && d.FS.Exists(composePath) {
		return true
	}
	return len(images) > 0
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func pyIsDigit(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
