// Command gi-preview shows the guided installer's window without the engine,
// with recorded engine output (internal/guidemo). It is a development tool:
// the release builds only ./cmd/jules-setup.
//
//	gi-preview -serve 127.0.0.1:8471   the page in a browser; /?scene=<page>&a=du|sie
//	                                   shows one page at its telling moment, / runs a replay
//	gi-preview -window -a du           the real WebView2 window replaying a run
//	                                   (build with -tags desktop,production,wv2runtime.error)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/guidemo"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func main() {
	serve := flag.String("serve", "", "serve the page on this loopback address, for a browser")
	window := flag.Bool("window", false, "open the real window replaying a run")
	addrFlag := flag.String("a", "du", "form of address: du or sie")
	pause := flag.Duration("pause", 400*time.Millisecond, "pause between two replayed engine lines")
	flag.Parse()

	cat, err := i18n.Default()
	if err != nil {
		log.Fatal(err)
	}
	addr, err := i18n.ParseAddress(*addrFlag)
	if err != nil {
		log.Fatal(err)
	}
	switch {
	case *window:
		st := gui.NewState(addr, guidemo.Profile(addr).Name)
		err := gui.Run(gui.RunConfig{Catalog: cat, State: st, Driver: &guidemo.Driver{Addr: addr, Pause: *pause}, Log: os.Stderr})
		if err != nil {
			log.Fatal(err)
		}
	case *serve != "":
		host, _, err := net.SplitHostPort(*serve)
		if err != nil || (host != "127.0.0.1" && host != "localhost") {
			log.Fatalf("-serve takes a loopback address such as 127.0.0.1:8471, got %q", *serve)
		}
		log.Fatal(http.ListenAndServe(*serve, newServer(cat, *pause)))
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// server answers the page's two calls over HTTP, as the window does over its bridge.
type server struct {
	cat   *i18n.Catalog
	pause time.Duration
	mu    sync.Mutex
	live  map[i18n.Address]*gui.Controller
}

func newServer(cat *i18n.Catalog, pause time.Duration) http.Handler {
	s := &server{cat: cat, pause: pause, live: map[i18n.Address]*gui.Controller{}}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(gui.Frontend()))
	mux.HandleFunc("/api/view", s.view)
	mux.HandleFunc("/api/act", s.act)
	return mux
}

func (s *server) addr(r *http.Request) i18n.Address {
	a, err := i18n.ParseAddress(r.URL.Query().Get("a"))
	if err != nil {
		return i18n.Du
	}
	return a
}

// controller is the live replay for one form of address.
func (s *server) controller(a i18n.Address) *gui.Controller {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.live[a]
	if !ok {
		st := gui.NewState(a, guidemo.Profile(a).Name)
		c = gui.NewController(s.cat, st, &guidemo.Driver{Addr: a, Pause: s.pause}, gui.Options{Log: io.Discard})
		c.Start()
		s.live[a] = c
	}
	return c
}

func (s *server) view(w http.ResponseWriter, r *http.Request) {
	var vm gui.ViewModel
	var err error
	if scene := r.URL.Query().Get("scene"); scene != "" {
		page := gui.PageID(scene)
		vm, err = gui.SceneView(s.cat, guidemo.Scene(page, s.addr(r)), page)
	} else {
		vm, err = s.controller(s.addr(r)).View()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(vm)
}

func (s *server) act(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Get("scene") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var body struct{ ID, Value string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.controller(s.addr(r)).Act(strings.TrimSpace(body.ID), body.Value); err != nil {
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintln(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
