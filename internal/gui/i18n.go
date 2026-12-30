package gui

import "sync"

// i18n keeps the interface strings for English and Persian. The Android client
// ships both, and the desktop build follows the same key names.
//
// Note on Persian: Fyne renders text left-to-right and does not shape Arabic
// script joins, so a Persian build reads as disconnected letters. The English
// interface stays the default and the translation is offered as a convenience
// for labels only.
type bundle struct {
	mu      sync.RWMutex
	lang    string
	strings map[string]string
}

var translations = map[string]map[string]string{
	"en": {},
	"fa": {
		"app.title":        "اسلیپ‌نت",
		"nav.home":         "خانه",
		"nav.profiles":     "پروفایل‌ها",
		"nav.scanner":      "اسکنر DNS",
		"nav.logs":         "گزارش‌ها",
		"nav.settings":     "تنظیمات",
		"nav.about":        "درباره",
		"home.connect":     "وصل شدن",
		"home.disconnect":  "قطع شدن",
		"home.reconnecting": "وصل شدن مجدد",
		"home.state":       "وضعیت",
		"home.upload":      "آپلود",
		"home.download":    "دانلود",
		"home.speed_up":    "سرعت آپلود",
		"home.speed_down":  "سرعت دانلود",
		"home.connections": "اتصال‌ها",
		"home.session":     "زمان اتصال",
		"home.proxy":       "آدرس پراکسی",
		"home.no_profile":  "پروفایلی انتخاب نشده است",
		"profiles.add":     "پروفایل جدید",
		"profiles.import":  "وارد کردن لینک",
		"profiles.export":  "خروجی گرفتن",
		"profiles.edit":    "ویرایش",
		"profiles.delete":  "حذف",
		"profiles.duplicate": "کپی",
		"profiles.select":  "انتخاب",
		"editor.title":     "ویرایش پروفایل",
		"editor.name":      "نام",
		"editor.tunnel":    "نوع تانل",
		"editor.domain":    "دامنه تانل",
		"editor.pubkey":    "کلید عمومی Noise",
		"editor.resolvers": "رزولورهای DNS",
		"editor.save":      "ذخیره",
		"editor.cancel":    "انصراف",
		"scanner.start":    "شروع اسکن",
		"scanner.stop":     "توقف",
		"scanner.running":  "در حال اسکن…",
		"logs.clear":       "پاک کردن",
		"logs.copy":        "کپی",
		"logs.save":        "ذخیره در فایل",
		"settings.theme":   "پوسته",
		"settings.language": "زبان",
		"settings.proxy":   "پراکسی محلی",
	},
}

var i18n = &bundle{lang: "en", strings: map[string]string{}}

func (b *bundle) setLang(lang string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if lang != "fa" {
		lang = "en"
	}
	b.lang = lang
	b.strings = translations[lang]
}

// t resolves a key, falling back to English when a translation is missing.
func (b *bundle) t(key string) string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if v, ok := b.strings[key]; ok && v != "" {
		return v
	}
	if v, ok := english[key]; ok {
		return v
	}
	return key
}

// english is the reference string table. Every label used by the GUI must be
// defined here; Persian entries override it when that language is selected.
var english = map[string]string{
	"app.title":      "SlipNet",
	"app.subtitle":   "Desktop",
	"nav.home":       "Home",
	"nav.profiles":   "Profiles",
	"nav.scanner":    "DNS Scanner",
	"nav.logs":       "Logs",
	"nav.settings":   "Settings",
	"nav.about":      "About",

	"home.connect":    "Connect",
	"home.disconnect": "Disconnect",
	"home.reconnecting": "Reconnecting…",
	"home.error":      "Error",
	"home.idle":       "Not connected",
	"home.state":      "Status",
	"home.upload":     "Uploaded",
	"home.download":   "Downloaded",
	"home.speed_up":   "Upload",
	"home.speed_down": "Download",
	"home.connections": "Connections",
	"home.failures":   "Failed",
	"home.session":    "Session",
	"home.proxy":      "Proxy address",
	"home.http":       "HTTP proxy",
	"home.dns":        "DNS stub",
	"home.tunnel":     "Tunnel",
	"home.no_profile": "No profile selected — pick one from the Profiles page.",
	"home.throughput": "Throughput (last 2 minutes)",
	"home.copy_socks": "Copy SOCKS5 address",
	"home.retry":      "Retry now",

	"profiles.title":    "Profiles",
	"profiles.add":      "New profile",
	"profiles.import":   "Import config",
	"profiles.export":   "Export all",
	"profiles.edit":     "Edit",
	"profiles.delete":   "Delete",
	"profiles.duplicate": "Duplicate",
	"profiles.select":   "Select",
	"profiles.selected": "Selected",
	"profiles.empty":    "No profiles yet. Create one or paste a slipnet:// config.",
	"profiles.count":    "profiles",
	"profiles.qr":       "Share (QR)",
	"profiles.connect":  "Connect",
	"profiles.pin":      "Pin",
	"profiles.unpin":    "Unpin",

	"editor.title_new":    "New profile",
	"editor.title_edit":   "Edit profile",
	"editor.name":         "Name",
	"editor.tunnel":       "Tunnel type",
	"editor.domain":       "Tunnel domain",
	"editor.pubkey":       "Noise public key (hex)",
	"editor.resolvers":    "DNS resolvers",
	"editor.keepalive":    "Keep-alive (ms)",
	"editor.listen_host":  "Listen host",
	"editor.listen_port":  "SOCKS5 port",
	"editor.transport":    "DNS transport",
	"editor.doh_url":      "DoH URL",
	"editor.save":         "Save profile",
	"editor.cancel":       "Cancel",
	"editor.section_basic": "Basics",
	"editor.section_dns":  "DNS tunnel",
	"editor.section_ssh":  "SSH",
	"editor.section_ssh_transport": "SSH transport",
	"editor.section_advanced": "Advanced",
	"editor.section_socks":    "SOCKS5",
	"editor.section_vaydns":   "VayDNS",
	"editor.section_proxy":    "Local proxy",
	"editor.socks_user":       "SOCKS5 username",
	"editor.socks_pass":       "SOCKS5 password",
	"editor.authoritative":    "Authoritative mode",
	"editor.stealth":          "NoizDNS stealth",
	"editor.payload_size":     "DNS payload size",
	"editor.resolver_mode":    "Resolver mode",
	"editor.spread":           "Round-robin spread",
	"editor.ssh_enabled":      "Chain SSH",
	"editor.ssh_user":         "SSH username",
	"editor.ssh_pass":         "SSH password",
	"editor.ssh_host":         "SSH host",
	"editor.ssh_port":         "SSH port",
	"editor.ssh_key":          "SSH private key (PEM)",
	"editor.ssh_key_pass":     "Key passphrase",
	"editor.ssh_tls":          "SSH over TLS",
	"editor.ssh_tls_sni":      "TLS SNI",
	"editor.ssh_ws":           "SSH over WebSocket",
	"editor.ssh_ws_path":      "WebSocket path",
	"editor.ssh_ws_tls":       "Use wss://",
	"editor.ssh_ws_host":      "WebSocket Host header",
	"editor.ssh_http":         "HTTP CONNECT proxy host",
	"editor.ssh_http_port":    "HTTP CONNECT proxy port",
	"editor.ssh_http_host_hdr": "HTTP CONNECT Host header",
	"editor.ssh_payload":      "Payload prefix",
	"editor.vay_compat":       "dnstt wire compatibility",
	"editor.vay_record":       "Record type",
	"editor.vay_qname":        "Max QNAME length",
	"editor.vay_rps":          "Queries per second",
	"editor.vay_labels":       "Max labels",
	"editor.vay_clientid":     "Client ID size",
	"editor.vay_udp_timeout":  "UDP timeout (ms)",
	"editor.vay_idle":         "Idle timeout (s)",
	"editor.vay_keepalive":    "Keepalive (s)",
	"editor.gso":              "GSO enabled",
	"editor.cc":               "Congestion control",
	"editor.not_supported":    "This tunnel type needs a core that is not built for desktop yet.",
	"editor.info_import":      "Paste one or more slipnet:// or vless:// configs exported from the Android app.",
	"editor.info_export":      "These configs can be imported by the Android app or the SlipNet CLI.",
	"editor.socks_server_port": "Remote SOCKS5 port",
	"editor.ssh_auth_type":    "SSH auth type",
	"editor.info_ssh":         "SSH is dialled directly; wrap it in TLS, WebSocket or HTTP CONNECT below.",
	"editor.info_socks":       "Traffic is chained to the remote SOCKS5 proxy at domain:port.",
	"editor.info_doh":         "DNS only: a local stub resolver forwards every query over HTTPS.",

	"scanner.title":       "DNS Scanner",
	"scanner.domain":      "Domain",
	"scanner.profile":     "Profile",
	"scanner.transport":   "Transport",
	"scanner.resolvers":   "Resolvers",
	"scanner.builtin":     "Built-in list",
	"scanner.file":        "From file…",
	"scanner.paste":       "Paste…",
	"scanner.concurrency": "Concurrency",
	"scanner.start":       "Start scan",
	"scanner.stop":        "Stop",
	"scanner.running":     "Scanning…",
	"scanner.e2e":         "Run end-to-end tunnel tests",
	"scanner.results":     "Results",
	"scanner.apply":       "Apply best resolvers to profile",
	"scanner.score":       "Score",
	"scanner.latency":     "Latency",
	"scanner.checks":      "Checks",
	"scanner.done":        "Scan finished",
	"scanner.none":        "No results yet.",
	"scanner.e2e_ok":      "E2E",

	"logs.title":   "Logs",
	"logs.clear":   "Clear",
	"logs.copy":    "Copy all",
	"logs.save":    "Save to file…",
	"logs.debug":   "Show debug lines",
	"logs.autoscroll": "Auto-scroll",
	"logs.filter":  "Filter",

	"settings.title":   "Settings",
	"settings.theme":   "Theme",
	"settings.accent":  "Accent colour",
	"settings.language": "Language",
	"settings.proxy":   "Local proxy",
	"settings.proxy_host": "Bind address",
	"settings.proxy_port": "Override SOCKS5 port",
	"settings.http":    "Also run an HTTP proxy",
	"settings.http_port": "HTTP port",
	"settings.udp":     "Allow SOCKS5 UDP (not tunneled)",
	"settings.debug":   "Debug logging",
	"settings.autoconnect": "Auto-connect profile",
	"settings.start_min": "Start minimized",
	"settings.tray":    "Minimize to tray",
	"settings.behaviour": "Behaviour",
	"settings.storage":  "Configuration file",
	"settings.open_dir": "Open folder",
	"settings.dns":      "Default resolver override",
	"settings.none":     "None",

	"about.title":  "About SlipNet Desktop",
	"about.body":   "A native Go desktop client for SlipNet, mirroring the Android app. Tunnel codecs come from the upstream dnstt/noizdns/vaydns projects; the engine, scanner, proxies and interface are written for the desktop.",
	"about.repo":   "Source",
	"about.license": "License",
	"about.version": "Version",
	"about.upstream": "Upstream project",

	"common.close":  "Close",
	"common.ok":     "OK",
	"common.apply":  "Apply",
	"common.copy":   "Copy",
	"common.paste":  "Paste here",
	"common.cancel": "Cancel",
	"common.confirm": "Confirm",
	"common.error":  "Error",
	"common.unsupported": "Not available",
}

func tr(key string) string { return i18n.t(key) }
