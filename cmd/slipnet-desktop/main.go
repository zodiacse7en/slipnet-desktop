// Command slipnet-desktop is the graphical SlipNet client: a native Go desktop
// application that manages profiles, runs the tunnel and exposes a local proxy.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/gui"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// buildFlavor is stamped into the binary at link time. The release workflow
// builds a second Windows executable with no application manifest embedded and
// stamps it "no-manifest", so the two archives can be told apart from the
// command line. It also guarantees the two binaries get different linker
// actions, so the diagnostic build cannot pick up a cached link of the other.
var buildFlavor = "release"

func main() {
	dir := flag.String("config", "", "directory for profiles and settings (default: the platform config dir)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	tunnelURI := flag.String("tunnel", "", "run this slipnet:// config without opening a window (like the SlipNet CLI)")
	debug := flag.Bool("debug", false, "print debug-level log lines in -tunnel mode")
	startPage := flag.String("page", "", "page to open on: home, profiles, scanner, logs or settings")
	flag.Parse()

	if *showVersion {
		fmt.Println("slipnet-desktop", gui.Version, buildFlavor)
		return
	}

	store, err := model.OpenStore(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "slipnet-desktop:", err)
		os.Exit(1)
	}
	bus := logx.NewBus(6000)
	e := engine.New(store, bus)

	if *tunnelURI != "" {
		os.Exit(runHeadless(store, e, bus, *tunnelURI, *debug))
	}

	app := gui.New(store, e, bus)
	if *startPage != "" {
		app.SetStartPage(*startPage)
	}
	runGUI(app, store)
}

// runGUI starts the interface, turning a startup crash into something the user
// can actually show us: the GUI subsystem build has no console on Windows, so a
// panic would otherwise vanish without a trace.
func runGUI(app *gui.App, store *model.Store) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		msg := fmt.Sprintf("slipnet-desktop stopped: %v\n\n%s\n", r, debug.Stack())
		fmt.Fprintln(os.Stderr, msg)
		if path, err := writeCrashLog(store.Path(), msg); err == nil {
			fmt.Fprintln(os.Stderr, "crash log written to", path)
		}
		os.Exit(1)
	}()
	app.Run()
}

// writeCrashLog appends the failure to a file next to the configuration.
func writeCrashLog(configPath, msg string) (string, error) {
	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "slipnet-desktop-crash.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return path, err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "\n==== %s ====\n%s", time.Now().Format(time.RFC3339), msg)
	return path, err
}

// runHeadless serves one config with no window, which is the quickest way to
// check a profile on a machine without a display. It exits on Ctrl-C.
func runHeadless(store *model.Store, e *engine.Engine, bus *logx.Bus, uri string, debug bool) int {
	p, err := model.ParseURI(uri)
	if err != nil {
		fmt.Fprintln(os.Stderr, "slipnet-desktop:", err)
		return 2
	}
	if p.Name == "" {
		p.Name = p.Domain
	}
	if debug {
		bus.SetMinLevel(logx.LevelDebug)
	} else {
		bus.SetMinLevel(logx.LevelInfo)
	}

	// Mirror the log bus on stderr so tunnel errors are visible.
	lines, cancelLines := bus.Subscribe()
	defer cancelLines()
	go func() {
		for entry := range lines {
			fmt.Fprintln(os.Stderr, entry.Format())
		}
	}()

	if err := e.ConnectProfile(p); err != nil {
		fmt.Fprintln(os.Stderr, "slipnet-desktop:", err)
		return 1
	}
	fmt.Printf("slipnet-desktop %s — profile %q (%s)\n", gui.Version, p.Name, p.Meta().Name)

	status, cancelStatus := e.Subscribe()
	defer cancelStatus()
	go func() {
		for st := range status {
			fmt.Printf("%-13s", st.State)
			if st.ProxyAddr != "" {
				fmt.Printf(" socks5://%s", st.ProxyAddr)
			}
			if st.HTTPAddr != "" {
				fmt.Printf(" http://%s", st.HTTPAddr)
			}
			if st.State == engine.StateConnected {
				fmt.Printf(" up %s down %s conns %d",
					fmtBytes(st.Up), fmtBytes(st.Down), st.Active)
			}
			if st.LastError != "" {
				fmt.Printf(" — %s", st.LastError)
			}
			fmt.Println()
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	got := <-sig
	fmt.Fprintf(os.Stderr, "\nreceived %s, disconnecting\n", got)
	e.Disconnect()
	e.Close()
	_ = store.Flush()
	return 0
}

func fmtBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
