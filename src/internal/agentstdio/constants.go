package agentstdio

import (
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
)

const (
	ReplayBuffer = 2000
	MaxSessions  = 32
	KeepFinished = 8
)

var KnownMethods = []string{
	"hello", "capabilities", "ping",
	"session.start", "session.stop", "session.list", "session.replay",
	"approval.resolve", "selfcheck",
}

const readChunk = 4096

func Constants() *pyjson.Object {
	methods := make([]any, 0, len(KnownMethods))
	for _, name := range KnownMethods {
		methods = append(methods, name)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("protocol_version", protocol.ProtocolVersion),
		pyjson.F("max_line_bytes", protocol.MaxLineBytes),
		pyjson.F("replay_buffer", ReplayBuffer),
		pyjson.F("max_sessions", MaxSessions),
		pyjson.F("keep_finished", KeepFinished),
		pyjson.F("known_methods", methods),
	)
}
