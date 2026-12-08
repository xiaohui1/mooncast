// Package fnmedia implements MoonCast's isolated, opt-in fnOS Media (trim.media)
// Unix Socket bridge.
//
// All fnOS environment probing, atomic Unix Socket takeover/restoration,
// trim.media HTTP protocol translation, search injection, 4K 302 anti-timeout
// playback orchestration, and self-check diagnostics are strictly encapsulated
// inside this package so MoonCast's core business modules remain completely clean.
package fnmedia
