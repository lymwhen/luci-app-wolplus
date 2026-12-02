# grdp fork patches (vs tomatome/grdp master, 2023-06-22, b1e80fa)

Patches required to cross-compile grdp with CGO_ENABLED=0 for OpenWrt targets,
and to make login failures observable. Delete this folder only together with
the replace directive in ../go.mod (or once these land upstream).

1. plugin/channel.go: removed the leftover `import "C"` line (no C identifiers
   are actually used; it forced cgo on the whole stack via t125 -> cliprdr).
   Also `StaticVirtualChannels` map value type int -> uint32 (untyped uint32
   constants overflow 32-bit int, breaking linux/386, linux/arm, linux/mips*).
2. plugin/cliprdr/cliprdr_stub.go (new): non-Windows stubs for symbols that
   upstream defines only in cliprdr_windows.go but references from the
   cross-platform cliprdr.go (Control, ClipWatcher, clipboard Win32 wrappers,
   CFSTR_* constants). Clipboard sync is unused by headless login, so all stubs
   are no-ops.
3. protocol/x224/x224.go: five silent `glog.Error` + return paths in
   recvConnectionConfirm (unpack error, NEG_FAILURE, HYBRID_EX, TLS and NLA
   startup failures) now Emit("error") so the client can fail fast instead of
   hanging until the caller-side timeout.
4. protocol/tpkt/tpkt.go: the four async read callbacks swallow socket errors
   without Emit("error"), which kills the receive pump silently; each now
   emits the error.
