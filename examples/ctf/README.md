# Demo CTF

`demo-ctf.json` describes a small two-question CTF for trying VMRunner end to
end. Both questions use per-session flags, so every player gets different ones.

## Try it

1. Build the image:

   ```sh
   scripts/build-demo-qcow2.sh
   ```

   It downloads an Ubuntu cloud image, installs the guest helper and its boot
   service, and writes `data/ctfs/demo-ctf/base.qcow2`. It needs `go`,
   `qemu-img`, `virt-customize` and `wget`.
2. In `/maker/`, create a CTF, upload that image, and add the two questions
   below with the same flag templates.
3. Publish it, then launch it from the dashboard.

## Questions

The console logs in as `ctf` automatically, and both files are in
`/var/lib/vmrunner/challenges`.

1. **Find the text flag.** The flag `flag{txt+<hmac>_txt}` is in `nope.txt`.
2. **Find the image flag.** The flag `flag{lol--<hmac>_img}` is in `yep.jpg`,
   so `strings yep.jpg` finds it.

## Keep the templates in step

The guest writes its flags at boot with
[`guest-share/place_flags.sh`](../../guest-share/place_flags.sh). Its templates
must match the ones in the maker character for character, or every answer is
rejected: `flag{text+<hmac>_txt}` and `flag{txt+<hmac>_txt}` are different
flags.

To build an image of your own, follow the
[image guide](../../docs/ISO_TO_QCOW2.md).
