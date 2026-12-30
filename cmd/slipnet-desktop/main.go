// Command slipnet-desktop is the graphical SlipNet client: a native Go desktop
// application that manages profiles, runs the tunnel and exposes a local proxy.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/gui"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

func main() {
	dir := flag.String("config", "", "directory for profiles and settings (default: the platform config dir)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("slipnet-desktop", gui.Version)
		return
	}

	store, err := model.OpenStore(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "slipnet-desktop:", err)
		os.Exit(1)
	}
	bus := logx.NewBus(6000)
	e := engine.New(store, bus)
	app := gui.New(store, e, bus)
	app.Run()
}
