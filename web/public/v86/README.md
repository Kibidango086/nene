# Alpine Linux VM assets (v86)

- `alpine-vmlinuz`, `alpine-initrd.gz`: Alpine Linux 3.25.1 x86 (i686) kernel
  7.3.9-0-lts and a custom initramfs built from `alpine-minirootfs-3.25.1-x86.tar.gz`
  plus the 9p/virtio kernel modules from `modloop-lts`.
  Source: https://dl-cdn.alpinelinux.org/alpine/latest-stable/releases/x86/
- `libv86.js`, `v86.wasm`: v86 x86 emulator (MIT, https://github.com/copy/v86)
- `seabios.bin`, `vgabios.bin`: SeaBIOS/VGABIOS images from copy.sh/v86
