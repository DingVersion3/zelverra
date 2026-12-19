// Package ollama manages the Ollama that runs Zelverra's local model.
//
// If the user already has Ollama installed and running, Zelverra uses it
// and only adds or removes its own model (FindExisting, Pull, Has, Delete).
// Otherwise, with the user's approval, a Manager downloads a private copy
// of one pinned Ollama release from Ollama's GitHub releases into
// Zelverra's data folder, checks it against a SHA-256 built into the app,
// and runs it only while Zelverra runs, on 127.0.0.1 and a private port,
// with its models in that folder. It needs no admin rights and changes
// nothing outside the folder; Remove deletes the copy and its models.
package ollama

import (
	"errors"
	"fmt"
	"runtime"
)

// PinnedVersion is the Ollama release Zelverra installs as its private
// copy. Changing it means updating every asset below from the release's
// GitHub API listing (name, exact byte size and SHA-256 digest).
const PinnedVersion = "0.40.24"

// releaseBase is where the pinned release's files are downloaded from.
const releaseBase = "https://github.com/ollama/ollama/releases/download/v" + PinnedVersion + "/"

// Asset is one file of the pinned release.
type Asset struct {
	Name   string // file name in the release, e.g. ollama-linux-amd64.tar.zst
	Size   int64  // exact size in bytes
	SHA256 string // lower-case hex digest
}

// URL is where the asset is downloaded from.
func (a Asset) URL() string { return releaseBase + a.Name }

// InstallOptions choose which files of the release to install.
type InstallOptions struct {
	// AMD adds the ROCm libraries AMD graphics cards need. Only Linux and
	// Windows on amd64 have them; elsewhere it is ignored.
	AMD bool
}

// ErrUnsupportedPlatform means the pinned release has no build for this
// operating system and processor.
var ErrUnsupportedPlatform = errors.New("ollama has no build for this computer")

// The pinned v0.40.24 assets, from
// gh api repos/ollama/ollama/releases/tags/v0.40.24.
var (
	assetLinuxAMD64 = Asset{
		Name:   "ollama-linux-amd64.tar.zst",
		Size:   1727167319,
		SHA256: "0c19ca9dd31b1c942442ddbe2eb901a9961ee55d127e3d0828f34cb4beef2245",
	}
	assetLinuxAMD64ROCm = Asset{
		Name:   "ollama-linux-amd64-rocm.tar.zst",
		Size:   1086132695,
		SHA256: "bf9e8b80f536ad40a653a9bb02179c094f804831aa5f364e1dd6817028d17a46",
	}
	assetLinuxARM64 = Asset{
		Name:   "ollama-linux-arm64.tar.zst",
		Size:   1795222095,
		SHA256: "d80d0c87e7b4a279982629c5df4e77f7b2c472ce95a587711e62218c915e375b",
	}
	assetWindowsAMD64 = Asset{
		Name:   "ollama-windows-amd64.zip",
		Size:   1784363396,
		SHA256: "facd06d85ff7375a14e8f32a0b32295357a8325500090b7768ab3d3b05dbda7d",
	}
	assetWindowsAMD64ROCm = Asset{
		Name:   "ollama-windows-amd64-rocm.zip",
		Size:   338625683,
		SHA256: "fa46cd6045b468e234568fd4ee2c445a87d3dc52beeacc981e1ea77d075093ad",
	}
	assetWindowsARM64 = Asset{
		Name:   "ollama-windows-arm64.zip",
		Size:   461115271,
		SHA256: "e10e01b07c6d50cd744e3e4c8d0cd9e03ffc0b5e4c3c0ef810d82c6f072b7e6e",
	}
	assetDarwin = Asset{
		Name:   "ollama-darwin.tgz",
		Size:   195073699,
		SHA256: "c80e7b0e96d5ba001f5c3a46c4d9eab36274c8a108c1523d093f68d0550a8eb1",
	}
)

// Assets lists the files to install on this computer, main archive first.
func Assets(opts InstallOptions) ([]Asset, error) {
	return assetsFor(runtime.GOOS, runtime.GOARCH, opts)
}

func assetsFor(goos, goarch string, opts InstallOptions) ([]Asset, error) {
	switch goos + "/" + goarch {
	case "linux/amd64":
		if opts.AMD {
			return []Asset{assetLinuxAMD64, assetLinuxAMD64ROCm}, nil
		}
		return []Asset{assetLinuxAMD64}, nil
	case "linux/arm64":
		return []Asset{assetLinuxARM64}, nil
	case "windows/amd64":
		if opts.AMD {
			return []Asset{assetWindowsAMD64, assetWindowsAMD64ROCm}, nil
		}
		return []Asset{assetWindowsAMD64}, nil
	case "windows/arm64":
		return []Asset{assetWindowsARM64}, nil
	case "darwin/amd64", "darwin/arm64":
		return []Asset{assetDarwin}, nil
	}
	return nil, fmt.Errorf("%w (%s/%s)", ErrUnsupportedPlatform, goos, goarch)
}

// unpackFactor is how much bigger an archive gets once unpacked, rounded
// up: the linux/amd64 archive (1.7 GB) unpacks to 2.7 GB, 1.6 times its
// size.
const unpackFactor = 2

// DiskNeeded estimates the free space an install of assets needs: the
// downloads plus the unpacked files, which exist together until the
// downloads are deleted at the end. Check it before calling Install.
func DiskNeeded(assets []Asset) int64 {
	var n int64
	for _, a := range assets {
		n += a.Size * (1 + unpackFactor)
	}
	return n
}

// binaryRel is where the ollama program sits inside an unpacked release.
func binaryRel(goos string) string {
	switch goos {
	case "windows":
		return "ollama.exe"
	case "darwin":
		return "ollama"
	}
	return "bin/ollama"
}
