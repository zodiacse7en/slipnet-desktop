module github.com/zodiacse7en/slipnet-desktop

go 1.24.4

require (
	fyne.io/fyne/v2 v2.6.1
	github.com/boombuler/barcode v1.0.1-0.20190219061119-83d0203dc7c5
	golang.org/x/crypto v0.40.0
	golang.org/x/net v0.42.0
	noizdns v0.0.0-00010101000000-000000000000
	vaydns-mobile v0.0.0-00010101000000-000000000000
)

replace (
	github.com/net2share/vaydns => github.com/anonvector/vaydns v0.0.0-20260410214353-a0ff70110d5e
	github.com/xtaci/kcp-go/v5 => github.com/net2share/kcp-go/v5 v5.0.0-20260325165956-416ba9d3856d
	noizdns => github.com/anonvector/noizdns v0.0.0-20260821095610-f76c585093c7
	vaydns-mobile => github.com/anonvector/vaydns-mobile v0.0.0-20260821095843-96b66d2f154e
	www.bamsoftware.com/git/dnstt.git => github.com/anonvector/dnstt v0.0.0-20260329163735-fcb87c37a1b3
)
