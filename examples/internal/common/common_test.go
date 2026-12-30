package common

import (
	"strings"
	"testing"

	"github.com/tari-project/ootle-go/ootle"
	"github.com/tari-project/ootle-go/transport"
)

func TestLoadEnv_TrimsWhitespaceAndIgnoresBlankOverrides(t *testing.T) {
	res := "resource_" + strings.Repeat("12", 32)
	t.Setenv("OOTLE_INDEXER_URL", "  http://127.0.0.1:19000  \n")
	t.Setenv("OOTLE_NETWORK", "  esmeralda\r\n")
	t.Setenv("OOTLE_TARI_RESOURCE", " \t"+res+"\n ")

	got := LoadEnv()
	if got.IndexerURL != "http://127.0.0.1:19000" {
		t.Errorf("IndexerURL = %q, want trimmed URL", got.IndexerURL)
	}
	if got.Network != ootle.NetworkEsmeralda {
		t.Errorf("Network = %q, want %q", got.Network, ootle.NetworkEsmeralda)
	}
	if got.TariResource != res {
		t.Errorf("TariResource = %q, want %q", got.TariResource, res)
	}

	t.Setenv("OOTLE_INDEXER_URL", "   \t\n")
	t.Setenv("OOTLE_NETWORK", "   ")
	t.Setenv("OOTLE_TARI_RESOURCE", "  \n")
	blank := LoadEnv()
	if blank.IndexerURL != transport.DefaultBaseURL {
		t.Errorf("blank OOTLE_INDEXER_URL = %q, want default %q", blank.IndexerURL, transport.DefaultBaseURL)
	}
	if blank.Network != ootle.NetworkLocalNet {
		t.Errorf("blank OOTLE_NETWORK = %q, want %q", blank.Network, ootle.NetworkLocalNet)
	}
	if blank.TariResource != "" {
		t.Errorf("blank OOTLE_TARI_RESOURCE = %q, want empty", blank.TariResource)
	}
}
