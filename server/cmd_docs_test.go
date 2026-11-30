package main

import (
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

type siteURLAPI struct{ plugin.API }

func (siteURLAPI) GetConfig() *model.Config {
	url := "https://mm.example.com/"
	cfg := &model.Config{}
	cfg.ServiceSettings.SiteURL = &url
	return cfg
}

type fixedSiteURLAPI struct {
	plugin.API
	url   string
	warns *int
}

func (a fixedSiteURLAPI) GetConfig() *model.Config {
	cfg := &model.Config{}
	cfg.ServiceSettings.SiteURL = &a.url
	return cfg
}

func (a fixedSiteURLAPI) LogWarn(string, ...any) {
	if a.warns != nil {
		*a.warns++
	}
}

func TestSiteURLRejectsUnsafeCharacters(t *testing.T) {
	const placeholder = siteURLPlaceholder
	cases := []struct{ in, want string }{
		{"https://mm.example.com/", "https://mm.example.com"},
		{"http://mm.internal:8065/sub/path", "http://mm.internal:8065/sub/path"},
		{"https://[::1]:8065", "https://[::1]:8065"},
		{"https://[2001:db8::1]/chat", "https://[2001:db8::1]/chat"},
		{"https://mm.example.com/a%20b", "https://mm.example.com/a%20b"},
		{"https://bücher.example/chat", "https://xn--bcher-kva.example/chat"},
		{"https://bücher.example:8065/über", "https://xn--bcher-kva.example:8065/%C3%BCber"},
		{"https://BÜCHER.example", "https://xn--bcher-kva.example"},
		{"https://mm\u2028.example.com", placeholder},
		{"https://mm.example.com/ü?x", placeholder},
		{"", placeholder},
		{"https://mm.example.com/a\u2028x", "https://mm.example.com/a%E2%80%A8x"},
		{"https://mm.example.com/a\u0085x", "https://mm.example.com/a%C2%85x"},
		{"https://mm.example.com/a\u2029x", "https://mm.example.com/a%E2%80%A9x"},
		{"https://mm.example.com/?team=x", placeholder},
		{"https://mm.example.com/#x", placeholder},
		{"https://mm.example.com/a\u00a0x", "https://mm.example.com/a%C2%A0x"},
		{"https://mm.example.com/a\x0cx", placeholder},
		{"mm.example.com", placeholder},
		{"https://mm.example.com/x)[evil](https://evil", "https://mm.example.com/x%29%5Bevil%5D%28https://evil"},
		{"https://mm.example.com/{{ .Labels.secret }}", "https://mm.example.com/%7B%7B%20.Labels.secret%20%7D%7D"},
		{"https://chat.bücher.de/o'brien", "https://chat.xn--bcher-kva.de/o%27brien"},
		{"https://mm.example.com/\"x", "https://mm.example.com/%22x"},
		{"https://mm.example.com/`x`", "https://mm.example.com/%60x%60"},
		{"https://mm.example.com/\\x", "https://mm.example.com/%5Cx"},
		{"https://mm.example.com/<x>", "https://mm.example.com/%3Cx%3E"},
		{"https://mm.example.com/a b", "https://mm.example.com/a%20b"},
		{"https://mm.example.com){{ .Labels.secret }}", placeholder},
		{"https://mm example.com", placeholder},
		{"https://mm.example.com/a\x7fb", placeholder},
		{"https://mm.example.com/\nx", placeholder},
	}
	for _, tc := range cases {
		p := &Plugin{}
		p.API = fixedSiteURLAPI{url: tc.in}
		if got := p.siteURL(); got != tc.want {
			t.Errorf("siteURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestUnsafeSiteURLWarnsOncePerValue(t *testing.T) {
	warns := 0
	p := &Plugin{}
	p.API = fixedSiteURLAPI{url: "https://mm.example.com/?x", warns: &warns}
	for range 3 {
		p.siteURL()
	}
	if warns != 1 {
		t.Errorf("unsafe SiteURL logged %d warnings, want 1", warns)
	}
	p.API = fixedSiteURLAPI{url: "https://mm.example.com/#y", warns: &warns}
	p.siteURL()
	p.siteURL()
	if warns != 2 {
		t.Errorf("a different unsafe SiteURL should warn again: got %d warnings, want 2", warns)
	}

	p = &Plugin{}
	p.API = fixedSiteURLAPI{url: "", warns: &warns}
	warns = 0
	p.siteURL()
	if warns != 0 {
		t.Errorf("unset SiteURL should not warn, got %d", warns)
	}
}

func TestHostileSiteURLCannotBreakRunbookLink(t *testing.T) {
	p := &Plugin{}
	for _, tc := range []struct{ siteURL, wantLink string }{
		{"https://mm.example.com/x){{ .Labels.secret }}", "(https://mm.example.com/x%29%7B%7B%20.Labels.secret%20%7D%7D/plugins/"},
		{"https://mm.example.com){{ .Labels.secret }}", "(https://CHANGE-ME-mattermost-site-url/plugins/"},
	} {
		p.API = fixedSiteURLAPI{url: tc.siteURL}
		out := renderReceiverYAML("high-cpu-usage--t-c", "https://mm.example/hooks/x", "alerts", p.runbookDefaultURL("high-cpu-usage"), p.siteURL()+webhookIconURL)
		if strings.Contains(out, "{{ .Labels.secret") || !strings.Contains(out, tc.wantLink) {
			t.Errorf("hostile SiteURL %q reached the receiver template:\n%s", tc.siteURL, out)
		}
	}
}

func newDocsTestPlugin() *Plugin {
	p := &Plugin{}
	p.API = siteURLAPI{}
	return p
}

func TestHandleDocsLinksToSiteInsteadOfPrintingDocs(t *testing.T) {
	p := newDocsTestPlugin()

	for _, cmd := range []string{"/alertmanager docs", "/alertmanager docs kubernetes", "/alertmanager docs nosuchtopic"} {
		got, err := p.handleDocs(&model.CommandArgs{Command: cmd})
		if err != nil {
			t.Fatalf("%q: %v", cmd, err)
		}
		for _, want := range []string{
			"https://mm.example.com/plugins/" + Manifest.Id + "/public/help/home.html",
			"/public/runbooks/home.html",
			"/public/help/prometheus-rules.html",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%q: reply missing %s: %s", cmd, want, got)
			}
		}
		if len(got) > 1500 {
			t.Errorf("%q: reply is %d bytes, docs must not be printed in chat", cmd, len(got))
		}
	}
}

func TestHandleDocsDeprecatedTopicLinksToThatPage(t *testing.T) {
	p := newDocsTestPlugin()
	got, err := p.handleDocs(&model.CommandArgs{Command: "/alertmanager docs kubernetes"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "public/help/kubernetes.html") || !strings.Contains(got, "deprecated") {
		t.Errorf("topic reply should link the page and say it is deprecated: %s", got)
	}

	bare, err := p.handleDocs(&model.CommandArgs{Command: "/alertmanager docs"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bare, "deprecated") {
		t.Errorf("bare docs should not mention deprecation: %s", bare)
	}
}
