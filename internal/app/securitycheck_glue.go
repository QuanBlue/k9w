package app

import (
	"net/netip"

	"github.com/QuanBlue/k9w/internal/config"
)

// TODO(merge): Use store.SecuritySecretName after the image and chart work lands.
const securitySecretName = "k9w-security"

func securityCheckGlue(_ *config.Config, _ string, _ []netip.Addr) SecurityCheckEngine {
	return SecurityCheckEngine{
		// TODO(merge): Set Scan to secscan.Scan and unwrap the ok result of secscan.AdviceFor.
		// TODO(merge): Supply the primary address policy to NewDirectProber and its own-account proxy adapter to NewProxyProber.
		// TODO(merge): Bind NewCombinedImageSource and scanner.WriteImageList to the shared images backend.
	}
}
