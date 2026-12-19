// Package protonumbering holds the test that enforces the protobuf numbering
// rule of CONTRIBUTING.md ("Pre-Release Schema and Protobuf Rules") over every
// leapmux message and enum. None may use `reserved`. AgentProvider keeps its
// assigned values even when a provider removal leaves a gap.
//
// LeapMux is pre-release, so a removed field moves every later field down
// instead of leaving a hole or a reservation. A hole is the trace of an edit
// that skipped that step, and nothing else catches it: protoc accepts any
// numbering.
package protonumbering
