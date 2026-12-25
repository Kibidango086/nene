# BusyBox Web (busybox.wasm)

Real BusyBox 1.37 compiled to WebAssembly with Emscripten, from
https://github.com/cryptool-org/busybox-wasm (binaries GPL-2.0, same BusyBox
project Alpine Linux ships as its core userland).

Nene mounts its VFS snapshot into this BusyBox's Emscripten filesystem before
each applet call and syncs changed files back afterwards. The shell syntax
(pipes, redirection, variables, globs) is provided by the LKL shell and
dispatches available applets (awk, sed, diff, grep, sort, uniq, cut, tr,
base64, hexdump, expr, bc, xargs, ...) to this real BusyBox binary.
