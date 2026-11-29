#!/bin/sh
# Cross-build the headless RDP login client for the router.
# Run inside messense/rust-musl-cross:aarch64-musl (see scripts/build_rdp_login.ps1).
#
# NOTES learned the hard way - do not "simplify" these:
#  * the image ships /root/.cargo/config.toml naming a linker that does not exist in it
#    (aarch64-linux-musl-gcc). The real prefix is aarch64-unknown-linux-musl-*, so linker/
#    CC/AR/RANLIB must be overridden, or cargo falls back to host ld and dies with
#    "Relocations in generic ELF (EM: 183)".
#  * do NOT point CARGO_HOME at a shared volume: it hides the image config, and stale
#    artefacts from another toolchain make proc-macro derivers fail the ABI hash check.
#  * do NOT build under qemu (--platform linux/arm64): emulated C compilation of ring takes
#    20+ min; the real cross gcc needs ~70 s.
#  * do NOT add -C target-feature=+crt-static to RUSTFLAGS: rustflags also apply to
#    proc-macros and break their ABI. The musl target already links statically.
set -e
T=aarch64-unknown-linux-musl
TU=$(echo $T | tr 'a-z-' 'A-Z_')
TC=$(echo $T | tr '-' '_')
export PATH=/usr/local/musl/bin:$PATH
export CARGO_TARGET_${TU}_LINKER=$T-gcc
export CC_${TC}=$T-gcc
export CXX_${TC}=$T-g++
export AR_${TC}=$T-ar
export RANLIB_${TC}=$T-ranlib
cd "$(dirname "$0")"
cargo build --release --target $T
B=$CARGO_TARGET_DIR/$T/release/wol-rdp-login
file $B
mkdir -p /repo/root/usr/share/wolplus
install -m 755 $B /repo/root/usr/share/wolplus/wol-rdp-login
ls -l /repo/root/usr/share/wolplus/wol-rdp-login