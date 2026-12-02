package api

import (
	"net/http"
	"path/filepath"
	"runtime"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/gamefolder"
)

// gameWritesAllowed refuses game-folder changes in a background supervisor on macOS, where a
// LaunchAgent cannot open folders under Desktop, Documents or Downloads (spec §4.4).
func (s *Server) gameWritesAllowed() error {
	if s.cfg.Background && runtime.GOOS == "darwin" {
		return errf(http.StatusConflict, "background",
			"ikemen-host runs in the background here; game folder changes need ikemen-host started from Finder or a terminal (macOS keeps background programs out of Desktop, Documents and Downloads)")
	}
	return nil
}

// gameBody is the body of POST /api/game/{action}.
type gameBody struct {
	Dir    string         `json:"dir"`
	Server string         `json:"server"` // the creator's server whose profile is written (default: the list's)
	Items  []string       `json:"items"`  // add-menu-items: which (default: every missing one)
	Engine *EngineAnswers `json:"engine"` // install-engine
	Zip    *ZipAnswers    `json:"zip"`    // zip
}

// gameAction is POST /api/game/inspect|write-profile|write-local-profile|add-menu-items|
// install-engine|zip. They run in the session the user started: on macOS a background
// ikemen-host (the LaunchAgent) cannot open folders under Desktop, Documents or Downloads, so
// it refuses them there (spec §4.4).
func (s *Server) gameAction(r *http.Request) (any, error) {
	var in gameBody
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(in.Dir) {
		return nil, badRequest("dir must be the game folder's full path")
	}
	in.Dir = filepath.Clean(in.Dir)
	action := r.PathValue("action")
	if action != "inspect" {
		if err := s.gameWritesAllowed(); err != nil {
			return nil, err
		}
	}
	if action != "inspect" && insideDir(s.st.Root, in.Dir) {
		return nil, badRequest("the ikemen-host data folder is inside this game folder; use another data folder")
	}
	ctx, cancel := ctxFor(r, 30*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	id := in.Server
	if id == "" && action != "inspect" && action != "install-engine" {
		var err error
		if id, err = s.creatorServer(); err != nil {
			return nil, err
		}
	}
	var res StepResult
	switch action {
	case "inspect":
		rep, err := gamefolder.Inspect(in.Dir)
		if err != nil {
			return nil, err
		}
		return map[string]any{"report": rep, "suggest": suggestIdentity(in.Dir, rep)}, nil
	case "write-profile", "write-local-profile":
		data, err := s.writeGameFiles(in.Dir, id, action == "write-profile", false, action == "write-local-profile", &res)
		if err != nil {
			return nil, err
		}
		res.Data = data
	case "add-menu-items":
		rep, err := gamefolder.Inspect(in.Dir)
		if err != nil {
			return nil, err
		}
		items := in.Items
		if len(items) == 0 {
			for _, it := range gamefolder.OnlineItems {
				if !rep.MenuItems[it] {
					items = append(items, it)
				}
			}
		}
		if len(items) == 0 {
			return map[string]any{"ok": true, "added": []string{}}, nil
		}
		backup, err := gamefolder.AddOnlineMenuItems(in.Dir, items)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "added": items, "backup": backup}, nil
	case "install-engine":
		e := in.Engine
		if e == nil || e.Mode == "" {
			return nil, badRequest("engine.mode is new, update or plan-update")
		}
		if e.Tag == "nightly" && !e.NightlyOK {
			return nil, badRequest("nightly is a moving build; confirm with nightly_ok")
		}
		repo := e.Repo
		if repo == "" {
			repo = forkrel.DefaultRepo
		}
		rel, err := gamefolder.FetchForkRelease(ctx, s.cfg.ForkClient, repo, e.Tag)
		if err != nil {
			return nil, err
		}
		platforms := e.Platforms
		if len(platforms) == 0 {
			platforms = []string{"windows", "linux", "macos"}
		}
		files, err := gamefolder.InstallEngine(ctx, s.cfg.ForkClient, rel, platforms, in.Dir, e.Mode, s.st.Path("backups"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "release": rel.Tag, "files": files}, nil
	case "zip":
		z := ZipAnswers{}
		if in.Zip != nil {
			z = *in.Zip
		}
		files, err := s.packageZip(in.Dir, z)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "files": files}, nil
	default:
		return nil, errf(http.StatusNotFound, "no_action", "unknown game action %q", action)
	}
	return res.finish(), nil
}
