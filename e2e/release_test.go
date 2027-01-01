//go:build e2e

package e2e

// The angelia release under test. CI keys its cache on this file.

const version = "0.4.0"

// checksums are the SHA-256 of the release archives, from checksums.txt of
// v0.4.0.
var checksums = map[string]string{
	"linux_amd64":  "e548a7687862bbfb8e72bc58911f34489ad957a91f1feb3759b5d5b8fcedb64d",
	"linux_arm64":  "6c199c431f3cfce895553f877fc674dd654eabf0b94454e006ecca77d80fc073",
	"darwin_amd64": "13e03d40c3105d14889a5d40558fe92a4737b3732e6a40b3db0d16d1614c05ef",
	"darwin_arm64": "48cf6551ddc968430adca2674fd31b74d5ab0f405f7f03aa1c2f35c222672ac5",
}
