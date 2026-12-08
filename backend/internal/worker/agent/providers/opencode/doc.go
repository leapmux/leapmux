// Package opencode implements the OpenCode provider, which drives OpenCode v2's
// native HTTP server (`opencode serve`) and reads its server-sent events. It also
// exports the OpenCode family base (FamilyBase) that the Kilo provider builds
// on, because Kilo is a fork of OpenCode. Only that family base runs on the ACP
// base.
package opencode
