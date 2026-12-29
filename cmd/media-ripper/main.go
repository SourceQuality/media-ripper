// Command media-ripper watches optical drives and rips what is inserted.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/sourcequality/media-ripper/internal/auth"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/discordbot"
	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
	"github.com/sourcequality/media-ripper/internal/tlsutil"
	"github.com/sourcequality/media-ripper/internal/udf"
	"github.com/sourcequality/media-ripper/internal/updates"
	"github.com/sourcequality/media-ripper/internal/web"
)

var version = "dev"

func usage() {
	fmt.Fprintf(os.Stderr, `media-ripper %s

Usage:
  media-ripper run    [-config FILE]            watch drives and rip (default)
  media-ripper scan   [-config FILE] [DEVICE]   dry run: scan, identify, select; no rip
  media-ripper check  [-config FILE]            validate config and required tools
  media-ripper eject  [DEVICE]                  open the tray
  media-ripper label  [DEVICE]                  print the disc label and fingerprint
  media-ripper passwd [-config FILE] [-user NAME]  set the web UI sign-in password
  media-ripper rollback                         go back to the version before the last update
  media-ripper version

Config file: -config FILE, $MR_CONFIG, /etc/media-ripper/config.yaml, ./config.yaml
`, version)
}

func main() {
	args := os.Args[1:]
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.Usage = usage
	cfgPath := fs.String("config", "", "config file")
	jsonOut := fs.Bool("json", false, "json output (scan, label)")
	userName := fs.String("user", "", "user name (passwd)")
	_ = fs.Parse(args)

	var self updates.Process
	switch cmd {
	case "run", "scan", "check", "eject", "label", "passwd":
		self = launchUpdate(cmd == "run")
	}
	var err error
	switch cmd {
	case "run":
		if err = runDaemon(*cfgPath, self); errors.Is(err, errRestart) {
			err = self.Restart()
		}
	case "scan":
		err = runScan(*cfgPath, fs.Arg(0), *jsonOut)
	case "check":
		err = runCheck(*cfgPath)
	case "eject":
		err = runEject(fs.Arg(0))
	case "label":
		err = runLabel(fs.Arg(0), *jsonOut)
	case "passwd":
		err = runPasswd(*cfgPath, *userName)
	case "rollback":
		err = runRollback()
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func findConfig(path string) string {
	if path != "" {
		return path
	}
	if p := os.Getenv("MR_CONFIG"); p != "" {
		return p
	}
	for _, p := range []string{"/etc/media-ripper/config.yaml", "config.yaml"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// updatesDir is where updates are kept: in the home folder, like MakeMKV's
// settings, so that nothing in the config file has to be read to find them.
func updatesDir() updates.Dir {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return updates.Dir{}
	}
	return updates.Dir{Path: filepath.Join(home, ".media-ripper", "updates")}
}

// launchUpdate starts the update that replaces this program, if there is one,
// and does not return then.
func launchUpdate(service bool) updates.Process {
	self, err := updatesDir().Launch(version, service)
	if err != nil {
		fmt.Fprintf(os.Stderr, "media-ripper %s: installed update not used: %v\n", version, err)
	}
	return self
}

// runRollback undoes the last update. It is the installed program that does
// it, so it works when the update does not.
func runRollback() error {
	from, to, err := updatesDir().RollBack(version)
	if err != nil {
		return err
	}
	fmt.Printf("Rolled back from %s to %s. To apply, run: systemctl restart media-ripper (Docker: docker restart media-ripper)\n", from, to)
	return nil
}

// errRestart ends the daemon so that an update can take over.
var errRestart = errors.New("restarting to update")

// restartLimit is how long the daemon may take to wind down for an update.
const restartLimit = 90 * time.Second

// checkLimit is how long the check of the tools can take, and libraryLimit how
// long the one of the library, before the log says that they do not respond.
const (
	checkLimit   = 40 * time.Second
	libraryLimit = 3 * time.Second
)

var stuckThreads = updates.Stuck // tests

// waitForThreads waits, for a while, for a drive or share that does not
// respond. A restart cannot get past it, and would hang with the web UI gone.
func waitForThreads(log *slog.Logger) {
	if stuckThreads() == 0 {
		return
	}
	log.Warn("restart waits for a drive or share that is not responding")
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if stuckThreads() == 0 {
			return
		}
	}
	log.Error("drive or share still not responding; restarting anyway")
}

func newLogger(cfg *config.Config) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(cfg.Log.Level) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if cfg.Log.Format == "json" {
		h = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(h)
}

// loadConfig reads the config file. unknown is about settings that a newer
// version saved there, which are left out.
func loadConfig(path string) (cfg *config.Config, unknown, err error) {
	cfg, err = config.Load(path)
	if err != nil && updatesDir().NewerRan(version) {
		unknown = err
		cfg, err = config.LoadNewer(path)
	}
	return cfg, unknown, err
}

func build(cfgPath string, updated bool) (*config.Config, *pipeline.Manager, *store.Store, *slog.Logger, error) {
	path := findConfig(cfgPath)
	cfg, unknown, err := loadConfig(path)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	log := newLogger(cfg)
	if unknown != nil {
		log.Warn("some settings are from a newer version and are ignored", "err", unknown)
	}
	if path != "" {
		log.Info("config loaded", "file", path)
	}
	st, err := store.Open(cfg.StateDir())
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("open state: %w", err)
	}
	m := pipeline.New(pipeline.Deps{Config: cfg, Store: st, Logger: log, Updated: updated})
	return cfg, m, st, log, nil
}

func runDaemon(cfgPath string, self updates.Process) error {
	cfg, m, st, log, err := build(cfgPath, self.Updated)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Noted at once: winding down can take longer than systemd waits, and a
	// start that is cut short must not count as one that failed.
	stopped := sync.OnceFunc(func() { updatesDir().Stopped(version) })
	// Not when this function ends with an error: that start did fail.
	defer context.AfterFunc(ctx, stopped)()
	m.Until(ctx)

	var restarting, interrupt atomic.Bool
	closeWeb := func() {}
	restart := func(now bool) {
		interrupt.Store(now)
		restarting.Store(true)
		stop()
		time.AfterFunc(restartLimit, func() {
			log.Error("still stopping; restarting anyway")
			waitForThreads(log)
			log.Error("restart", "err", self.Restart())
			os.Exit(1)
		})
	}
	ready := func() error { return canStart(m.Config().Path, cfg) }
	watcher := &updates.Watcher{Current: version, Logger: log, Dir: updatesDir(), Busy: m.Busy, Used: m.Used,
		Settings: func() updates.Settings {
			u := m.Config().Updates
			return updates.Settings{Check: u.Check, Auto: u.Auto, Repo: u.Repo, Token: u.Token}
		},
		Tell:    func(n updates.Notice) { m.TellUpdate(version, n) },
		Ready:   ready,
		Restart: func() { restart(false) }}
	go watcher.Run(ctx)

	if cfg.Web.Enabled {
		srv := &web.Server{Manager: m, Store: st, Version: version, Logger: log, Updates: watcher,
			Restart: func(now bool) {
				log.Info("restarting")
				watcher.UseReady()
				restart(now)
			},
			CanStart: ready,
			Stopping: func() bool { return ctx.Err() != nil }}
		hs := &http.Server{Addr: cfg.Web.Listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
		ln, err := net.Listen("tcp", cfg.Web.Listen)
		if err != nil {
			return fmt.Errorf("listen %s: %w", cfg.Web.Listen, err)
		}
		servers := []*http.Server{hs}
		if cfg.Web.TLS == "off" {
			go serve(hs, ln, log)
			log.Info("web ui", "listen", cfg.Web.Listen, "tls", "off")
		} else {
			cert, err := webCertificate(cfg)
			if err != nil {
				return err
			}
			srv.TLS = &web.TLSInfo{Mode: cfg.Web.TLS, Fingerprint: tlsutil.Fingerprint(cert), Expires: tlsutil.Expiry(cert)}
			tlsL, plainL := tlsutil.Split(ln)
			hs.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
			// Plain http:// on the same port goes to https://.
			redirect := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Not for good: HTTPS can be switched off again.
				w.Header().Set("Cache-Control", "no-store")
				http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			})}
			servers = append(servers, redirect)
			go serve(hs, tls.NewListener(tlsL, hs.TLSConfig), log)
			go serve(redirect, plainL, log)
			log.Info("web ui", "listen", cfg.Web.Listen, "tls", cfg.Web.TLS, "fingerprint", srv.TLS.Fingerprint, "expires", srv.TLS.Expires.Format("2006-01-02"))
		}
		closeWeb = func() {
			sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			for _, s := range servers {
				_ = s.Shutdown(sctx)
			}
		}
		go func() {
			// For a restart it stays up until the rest has wound down.
			if <-ctx.Done(); !restarting.Load() {
				closeWeb()
			}
		}()
	}
	writeMakeMKVSettings(cfg, log)
	// Not waited for: the library can be on a share that is down, and MakeMKV
	// can wait for a drive that does not respond.
	go checkLibrary(cfg, log)
	go func() {
		late := time.AfterFunc(checkLimit, func() { log.Error("startup check failed", "err", "MakeMKV is not responding") })
		defer late.Stop()
		if err := checkTools(ctx, cfg, log); err != nil && ctx.Err() == nil {
			log.Error("startup check failed", "err", err)
		}
	}()
	// Buttons on Discord messages arrive over the bot's Gateway connection.
	if d := cfg.Notify.Discord; d.Buttons && d.BotToken != "" {
		bot := &discordbot.Bot{Token: d.BotToken, AppID: d.ApplicationID, Allowed: d.AllowedUsers, Logger: log,
			Handle: func(ctx context.Context, in discordbot.Interaction) string {
				log.Info("discord button", "action", in.CustomID, "user", in.UserName)
				defer m.Begin()()
				return m.DiscordAction(ctx, in.CustomID, in.Values...)
			},
			// "Set as movie" / "Set as TV show": a search form, then a menu
			// of what the search found.
			Modal: func(in discordbot.Interaction) *discordbot.Modal { return m.DiscordModal(in.CustomID) },
			Submit: func(ctx context.Context, in discordbot.Interaction) discordbot.Menu {
				log.Info("discord search", "form", in.CustomID, "user", in.UserName)
				return m.DiscordSearch(ctx, in.CustomID, in.Fields)
			}}
		go bot.Run(ctx)
	}
	log.Info("media-ripper started", "version", version, "output", cfg.Output.Path, "drives", cfg.Drives)
	err = m.Run(ctx)
	if errors.Is(err, context.Canceled) {
		stopped()
		if restarting.Load() {
			if !interrupt.Load() {
				m.Finish()
			}
			waitForThreads(log)
			closeWeb()
			return errRestart
		}
		log.Info("stopped")
		return nil
	}
	return err
}

// canStart says why the daemon would not start with the settings saved at
// path. running are the ones it runs with. Without this, a restart from the
// web UI could take the web UI away.
func canStart(path string, running *config.Config) error {
	next, _, err := loadConfig(path)
	if err != nil {
		return err
	}
	if _, err := store.Open(next.StateDir()); err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	if err := os.MkdirAll(next.RipDir(), 0o775); err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	if !next.Web.Enabled {
		return nil
	}
	if next.Web.TLS != "off" {
		if _, err := webCertificate(next); err != nil {
			return fmt.Errorf("certificate: %w", err)
		}
	}
	now := ""
	if running.Web.Enabled {
		now = running.Web.Listen
	}
	return canListen(next.Web.Listen, now)
}

// canListen says why the web UI could not listen on addr once the address it
// uses now, "" for none, is free again.
func canListen(addr, now string) error {
	to, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return err
	}
	if to.Port == 0 {
		return fmt.Errorf("listen address %q: port missing", addr)
	}
	all := func(ip net.IP) bool { return ip == nil || ip.IsUnspecified() }
	if cur, err := net.ResolveTCPAddr("tcp", now); err == nil && now != "" && cur.Port == to.Port {
		switch {
		case all(cur.IP) || cur.IP.Equal(to.IP):
			// Nobody else has the port there. Is it an address of this machine?
			addr = (&net.TCPAddr{IP: to.IP, Zone: to.Zone}).String()
		case all(to.IP):
			// This app is in the way of trying.
			if listeners(to.Port) > 1 {
				return fmt.Errorf("listen %s: %w", addr, syscall.EADDRINUSE)
			}
			return nil
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return ln.Close()
}

// listeners counts who listens on a port, on any address.
func listeners(port int) (n int) {
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, _ := os.ReadFile(file)
		for _, line := range strings.Split(string(data), "\n") {
			// "0: 0100007F:1F90 00000000:0000 0A …", 0A for listening
			if f := strings.Fields(line); len(f) > 3 && f[3] == "0A" && strings.HasSuffix(f[1], fmt.Sprintf(":%04X", port)) {
				n++
			}
		}
	}
	return n
}

// writeMakeMKVSettings comes before anything runs MakeMKV: its key is in there.
func writeMakeMKVSettings(cfg *config.Config, log *slog.Logger) {
	if cfg.MakeMKV.WriteSettings {
		if err := makemkv.WriteSettings(cfg.MakeMKV.SettingsDir, cfg.MakeMKV.Key, makemkv.SelectionString(cfg.Selection.Languages)); err != nil {
			log.Warn("write makemkv settings", "err", err)
		}
	}
}

func checkTools(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	var errs []error
	if _, err := exec.LookPath(cfg.MakeMKV.Binary); err != nil {
		errs = append(errs, fmt.Errorf("%s not found", cfg.MakeMKV.Binary))
	} else {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		version, err := (&makemkv.Client{Binary: cfg.MakeMKV.Binary}).Probe(ctx)
		cancel()
		if err != nil {
			errs = append(errs, err)
		} else {
			fmt.Printf("makemkv: v%s\n", version)
		}
	}
	if cfg.PostProcess.Mode == "remux" {
		_, e1 := exec.LookPath("mkvmerge")
		_, e2 := exec.LookPath("ffmpeg")
		if e1 != nil && e2 != nil {
			log.Warn("postprocess.mode is remux but neither mkvmerge nor ffmpeg is installed; files will be delivered as MakeMKV wrote them")
		}
	}
	if ctx.Err() != nil {
		return ctx.Err() // the daemon has ended meanwhile: leave nothing behind
	}
	if err := os.MkdirAll(cfg.Workspace, 0o775); err != nil {
		errs = append(errs, fmt.Errorf("workspace: %w", err))
	}
	return errors.Join(errs...)
}

// checkLibrary warns when output.path is not there. It is only waited for so
// long: looking at a network share that is down blocks until it is back.
func checkLibrary(cfg *config.Config, log *slog.Logger) {
	found := make(chan bool, 1)
	go func() {
		st, err := os.Stat(cfg.Output.Path)
		found <- err == nil && st.IsDir()
	}()
	select {
	case ok := <-found:
		if !ok {
			log.Warn("output.path is not an existing directory yet", "path", cfg.Output.Path)
		}
	case <-time.After(libraryLimit):
		log.Warn("output.path is not responding", "path", cfg.Output.Path)
	}
}

func runCheck(cfgPath string) error {
	cfg, _, _, log, err := build(cfgPath, false)
	if err != nil {
		return err
	}
	// Check the key the daemon would use, not whatever is on disk now.
	writeMakeMKVSettings(cfg, log)
	if err := checkTools(context.Background(), cfg, log); err != nil {
		return err
	}
	checkLibrary(cfg, log)
	drives := cfg.Drives
	if len(drives) == 0 {
		drives = drive.Discover()
	}
	for _, p := range drives {
		d, err := drive.Open(p)
		if err != nil {
			fmt.Printf("%s: %v\n", p, err)
			continue
		}
		st, err := d.Status()
		if err != nil {
			fmt.Printf("%s: %v\n", p, err)
			continue
		}
		fmt.Printf("%s: %s\n", p, st)
	}
	if len(drives) == 0 {
		fmt.Println("no optical drives found")
	}
	fmt.Println("ok")
	return nil
}

func runScan(cfgPath, device string, asJSON bool) error {
	_, m, _, _, err := build(cfgPath, false)
	if err != nil {
		return err
	}
	device = pickDevice(device)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	job, err := m.ScanOnly(ctx, device)
	if job != nil {
		snap := job.Snapshot()
		if asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(snap)
		} else {
			for _, l := range snap.Log {
				fmt.Println(l.Message)
			}
		}
	}
	return err
}

func runEject(device string) error {
	d, err := drive.Open(pickDevice(device))
	if err != nil {
		return err
	}
	return d.Eject()
}

func runLabel(device string, asJSON bool) error {
	d, err := drive.Open(pickDevice(device))
	if err != nil {
		return err
	}
	fp, label, err := d.Fingerprint()
	if err != nil {
		return err
	}
	hint := metadata.ParseLabel(label)
	// TheDiscDB's content hash, from the file sizes on the disc.
	var hash, hashErr string
	if files, err := udf.ListDevice(pickDevice(device)); err != nil {
		hashErr = err.Error()
	} else if h, err := udf.ContentHash(files); err != nil {
		hashErr = err.Error()
	} else {
		hash = h
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"fingerprint": fp, "label": label, "hint": hint, "content_hash": hash})
	}
	fmt.Printf("label: %s\nfingerprint: %s\nquery: %s\n", label, fp, hint.Query)
	if hash != "" {
		fmt.Printf("content hash: %s\n", hash)
	} else {
		fmt.Printf("content hash: unavailable (%s)\n", hashErr)
	}
	if hint.Year > 0 {
		fmt.Printf("year: %d\n", hint.Year)
	}
	if hint.Season > 0 {
		fmt.Printf("season: %d\n", hint.Season)
	}
	if hint.Disc > 0 {
		fmt.Printf("disc: %d\n", hint.Disc)
	}
	return nil
}

func pickDevice(device string) string {
	if device != "" {
		return device
	}
	if d := drive.Discover(); len(d) > 0 {
		return d[0]
	}
	return "/dev/sr0"
}

// runPasswd sets the web UI account from the command line, for the first
// account on a headless install or when the password is lost. The
// password is read from the terminal without echo, or from stdin.
func runPasswd(cfgPath, user string) error {
	path := findConfig(cfgPath)
	if path == "" {
		path = config.DefaultPath()
	}
	cfg, _, err := loadConfig(path)
	if err != nil {
		return err
	}
	if user == "" {
		user = cfg.Auth.Username
	}
	if user == "" {
		return errors.New("no account yet: give the user name with -user NAME")
	}
	pw, err := readPassword("New password for " + user + ": ")
	if err != nil {
		return err
	}
	if term := isTerminal(); term {
		again, err := readPassword("Again: ")
		if err != nil {
			return err
		}
		if again != pw {
			return errors.New("the passwords do not match")
		}
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	cfg.Auth.Username, cfg.Auth.PasswordHash, cfg.Auth.Enabled = user, hash, true
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Printf("Password set for %s in %s. A running service picks it up after: systemctl restart media-ripper\n", user, path)
	return nil
}

func isTerminal() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// readPassword reads one line; on a terminal the typing is hidden (stty).
func readPassword(prompt string) (string, error) {
	if isTerminal() {
		fmt.Fprint(os.Stderr, prompt)
		off := exec.Command("stty", "-echo")
		off.Stdin = os.Stdin
		if off.Run() == nil {
			defer func() {
				on := exec.Command("stty", "echo")
				on.Stdin = os.Stdin
				_ = on.Run()
				fmt.Fprintln(os.Stderr)
			}()
		}
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no password given")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func serve(hs *http.Server, l net.Listener, log *slog.Logger) {
	if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		log.Error("http server", "err", err)
	}
}

// webCertificate is the HTTPS certificate: your own files, or one made on
// this machine and kept with the state (renewed before it expires).
func webCertificate(cfg *config.Config) (tls.Certificate, error) {
	if cfg.Web.TLS == "files" {
		return tlsutil.Load(cfg.Web.TLSCert, cfg.Web.TLSKey)
	}
	return tlsutil.SelfSigned(filepath.Join(cfg.StateDir(), "tls"), tlsutil.Names(cfg.Web.TLSHosts), tlsutil.Required(cfg.Web.TLSHosts), time.Now())
}
