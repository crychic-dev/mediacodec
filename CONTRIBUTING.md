# Contributing

Run checks from the root of the github.com/crychic-dev/mediacodec module.
Include the OS, GPU, driver, backend and test output in hardware reports.
Tests skip when required hardware or reference tools such as ffmpeg and ffprobe are missing.

## Testing

```sh
go test ./...
CGO_ENABLED=0 go test ./...   # exercises the cgo-free callback path
go vet -asmdecl=false ./...   # asmdecl does not know goasm's calling convention in internal/dav1d/cdav1d
./scripts/gen-dav1d.sh -check ../goasm   # the generated dav1d is what the pinned goasm and dav1d give (needs LLVM_BIN)
./scripts/crossbuild.sh       # CGO_ENABLED=0 builds for every target
./scripts/mobilebuild.sh      # cgo builds for ios/arm64 (device, Simulator), the Android backend type-check and, with the NDK, android
./scripts/browser_test.sh . ./internal/webcodecs   # browser: the conformance tests in headless Chrome through WebCodecs, against ffmpeg
MEDIACODEC_BACKENDS=vaapi go test -count=1 .   # Linux: one backend at a time
./scripts/vaapi_fake_driver_test.sh   # VA-API backend against the fake driver (uses docker, or nix on Linux with --nix)
./scripts/linux_audio_test.sh         # Linux audio backends in containers of five distributions (needs docker)
./scripts/glycin_test.sh              # package picture with glycin from nixpkgs (needs nix)
```

After rerunning checks, refresh the corresponding knowledge evidence with
python3 scripts/knowledge_refresh_basis.py . --apply and review the diff.
