// Package acp supplies the shared base for the Agent Client Protocol.
// Devin CLI and Grok Build use it.
//
// Base owns the JSON-RPC process and session state. It handles shared protocol messages.
// A provider calls Start with a StartSpec. Its Configure function returns Hooks that supply its extensions.
package acp
