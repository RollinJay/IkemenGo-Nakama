package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ReleasesURL is where volunteers download ikemen-host (the ready-to-paste invite message).
var ReleasesURL = "https://github.com/" + forkrel.DefaultRepo + "/releases"

// InviteAnswer is POST /api/invites' answer. The fingerprint is separate from the message on
// purpose: it must reach the volunteer another way (spec §1.2).
type InviteAnswer struct {
	Code        string           `json:"code"`
	Invite      hostproto.Invite `json:"invite"`
	FileName    string           `json:"file_name"`
	Message     string           `json:"message"`
	Fingerprint string           `json:"fingerprint"`
}

// postInvite is POST /api/invites {server, region, label, lock_region, note, days}.
func (s *Server) postInvite(r *http.Request) (any, error) {
	var in struct {
		Server     string `json:"server"`
		Region     string `json:"region"`
		Label      string `json:"label"`
		LockRegion *bool  `json:"lock_region"`
		Note       string `json:"note"`
		Days       int    `json:"days"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Server == "" {
		id, err := s.creatorServer()
		if err != nil {
			return nil, err
		}
		in.Server = id
	}
	if in.Days < 0 || time.Duration(in.Days)*24*time.Hour > creator.MaxInviteTTL {
		return nil, badRequest("an invite is valid for 1-%d days", int(creator.MaxInviteTTL/(24*time.Hour)))
	}
	if in.Label == "" {
		in.Label = Regions[in.Region]
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	region := hostproto.InviteRegion{ID: in.Region, Label: in.Label, Locked: boolOr(in.LockRegion, true)}
	code, inv, err := creator.NewInvite(s.st, in.Server, region, in.Note, time.Duration(in.Days)*24*time.Hour)
	if err != nil {
		return nil, err
	}
	fp, _ := creator.Fingerprint(s.st)
	game := "game"
	if gs, err := inv.GameSettings(); err == nil {
		game = gs.Game
	}
	return InviteAnswer{Code: code, Invite: inv, Fingerprint: fp, FileName: game + "-" + in.Region + ".ikinvite",
		Message: "Download IKEMEN Server Host from " + ReleasesURL + ", choose 'I have an invite code' and paste this code."}, nil
}

func (s *Server) getInvites(r *http.Request) (any, error) {
	l, err := creator.ListInvites(s.st)
	if err != nil {
		return nil, err
	}
	if l == nil {
		l = []creator.InviteRecord{}
	}
	return l, nil
}

func (s *Server) deleteInvite(r *http.Request) (any, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	err := creator.RevokeInvite(s.st, r.PathValue("id"))
	if errors.Is(err, creator.ErrNoInvite) {
		return nil, errf(http.StatusNotFound, "no_invite", "there is no such invite")
	}
	return nil, err
}

func (s *Server) approveCheck(r *http.Request) (any, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 2*time.Minute)
	defer cancel()
	return creator.CheckReply(ctx, s.st, in.Code, s.prober())
}

// approveAccept is POST /api/approve/accept {code, allow_names}: re-checks, adds the host and
// publishes.
func (s *Server) approveAccept(r *http.Request) (any, error) {
	var in struct {
		Code       string `json:"code"`
		AllowNames bool   `json:"allow_names"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 2*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	l, err := creator.AcceptReply(ctx, s.st, in.Code, s.prober(), in.AllowNames)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "seq": l.Seq, "servers": l.Servers}, nil
}

func (s *Server) getHosts(r *http.Request) (any, error) {
	l, err := creator.HostsStatus(s.st)
	if err != nil {
		return nil, err
	}
	if l == nil {
		l = []creator.HostStatus{}
	}
	return l, nil
}

// hostAction is POST /api/hosts/{id}/pause|resume|remove; each publishes again.
func (s *Server) hostAction(r *http.Request) (any, error) {
	status, ok := map[string]string{"pause": creator.HostPaused, "resume": creator.HostActive, "remove": creator.HostRemoved}[r.PathValue("action")]
	if !ok {
		return nil, errf(http.StatusNotFound, "no_action", "unknown host action")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := creator.SetHostStatus(s.st, r.PathValue("id"), status); err != nil {
		return nil, err
	}
	ls, err := creator.LoadListState(s.st)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": true, "seq": ls.Seq}
	if ls.LastError != "" {
		out["publish_error"] = ls.LastError
	}
	return out, nil
}

// postPublish is POST /api/publish {export_dir}: signs and publishes the list now; with
// export_dir it also writes servers.json, info.json and the modules bundle there, for another
// web server (spec §1.6 publish --export-dir).
func (s *Server) postPublish(r *http.Request) (any, error) {
	var in struct {
		ExportDir string `json:"export_dir"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	l, err := creator.Publish(s.st)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": true, "seq": l.Seq, "servers": len(l.Servers)}
	if in.ExportDir != "" {
		files, err := s.exportFiles(l.DefaultServer, in.ExportDir)
		if err != nil {
			return nil, err
		}
		out["export_files"] = files
	}
	return out, nil
}

// exportFiles writes the latest signed list, the default server's signed info.json and its
// modules bundles into dir.
func (s *Server) exportFiles(id, dir string) ([]string, error) {
	if !filepath.IsAbs(dir) {
		return nil, badRequest("the export folder must be an absolute path")
	}
	if insideDir(dir, s.st.Root) {
		return nil, badRequest("the export folder must not be inside the data folder")
	}
	env, _, err := creator.LatestPublished(s.st)
	if err != nil {
		return nil, err
	}
	if _, err := publicinfo.WriteInfo(s.st, id); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "modules"), 0o755); err != nil {
		return nil, err
	}
	var files []string
	write := func(name string, b []byte) error {
		if err := publicinfo.WriteFileAtomic(filepath.Join(dir, filepath.FromSlash(name)), b); err != nil {
			return err
		}
		files = append(files, name)
		return nil
	}
	if err := write("servers.json", hostproto.MarshalEnvelope(env)); err != nil {
		return nil, err
	}
	pub := publicinfo.PublicDir(s.st, id)
	info, err := os.ReadFile(filepath.Join(pub, "info.json"))
	if err != nil {
		return nil, err
	}
	if err := write("info.json", info); err != nil {
		return nil, err
	}
	mods, _ := os.ReadDir(filepath.Join(pub, "modules"))
	for _, m := range mods {
		if !m.Type().IsRegular() {
			continue
		}
		f, err := os.Open(filepath.Join(pub, "modules", m.Name()))
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, 64<<20))
		f.Close()
		if err != nil {
			return nil, err
		}
		if err := write("modules/"+m.Name(), b); err != nil {
			return nil, fmt.Errorf("modules: %w", err)
		}
	}
	return files, nil
}
