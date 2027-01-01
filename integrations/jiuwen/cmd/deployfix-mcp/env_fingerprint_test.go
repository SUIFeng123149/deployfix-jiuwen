package main

import (
	"testing"

	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/pyjson"
)

func TestEnvFingerprintModelsPreservesDockerAndRuntimeFacts(t *testing.T) {
	docker := "Docker version 29.9.3"
	runtime := "v20.11.0"
	exec := "C:\\Program Files\\nodejs\\node.exe"
	facts := &envfingerprint.Fingerprint{
		System: ptrString("Windows"), Machine: ptrString("AMD64"), Platform: ptrString("win32"),
		DockerVersion: &docker, EnvKind: "bare",
		Runtimes: &pyjson.Object{}, RuntimeExec: &pyjson.Object{}, Tools: &pyjson.Object{},
	}
	// Build objects without relying on unexported fields: use the public
	// constructor and Set methods.
	facts.Runtimes = pyjson.NewObjectFrom(pyjson.F("node", runtime))
	facts.RuntimeExec = pyjson.NewObjectFrom(pyjson.F("node", exec))
	facts.Tools = pyjson.NewObjectFrom(pyjson.F("npm", "10.9.0"))
	out := envFingerprintModels(facts)
	if out.DockerVersion == nil || *out.DockerVersion != docker {
		t.Fatalf("docker version lost: %+v", out.DockerVersion)
	}
	if out.Runtimes["node"] == nil || *out.Runtimes["node"] != runtime {
		t.Fatalf("runtime map lost: %+v", out.Runtimes)
	}
	if out.RuntimeExec["node"] != exec {
		t.Fatalf("runtime exec map lost: %+v", out.RuntimeExec)
	}
}

func ptrString(value string) *string { return &value }
