// GET /api/state, reshaped for the pages. The API's State (internal/api/state.go) keeps each
// server as {config, status, settings, mirror, ...}; the pages read one flat object per server,
// the machine facts of the first step, the creator's keys and the setup in progress.

// Status field names: the supervisor's ServerStatus has no JSON tags, so it arrives with Go's
// field names.
function serverStatus(x) {
  if (!x) return {};
  return {
    components: x.Components || x.components || {},
    last_error: x.LastError || x.last_error || '',
    started: x.Started || x.started,
    cert_expiry: x.CertExpiry || x.cert_expiry,
    cert_obtained: !!(x.CertObtained || x.cert_obtained),
  };
}

export function normalizeState(raw) {
  raw = raw || {};
  const sys = raw.system || {};
  const st = { raw };
  st.app = { version: raw.version || '', os: raw.os, arch: raw.arch, releases_url: raw.releases_url || '', test_mode: !!raw.test_mode, running: !!raw.supervisor_running };
  st.test_mode = !!raw.test_mode;
  st.host = raw.host || {};
  st.autostart = raw.autostart || {};
  st.update = raw.update || null;
  st.duckdns_token_saved = !!raw.duckdns_token_saved;
  st.machine = {
    os: sys.os || raw.os, arch: sys.arch || raw.arch, free_bytes: sys.free_bytes, is_admin: !!sys.is_admin, is_root: !!sys.is_root,
    data_dir: sys.data_dir || raw.data_dir, non_ascii: !!sys.non_ascii, suggest_dir: sys.suggest_dir || '', smart_app_control: sys.smart_app_control || '',
    components: (raw.machine || {}).components || {}, errors: (raw.machine || {}).errors || {},
  };
  const wl = raw.wake_lock || {};
  st.machine_status = { kept_awake: !!wl.Held, wake_lock_error: wl.Disabled ? '' : wl.Error || '', wake_lock_off: !!wl.Disabled };
  st.servers = (raw.servers || []).map((v) => {
    const c = v.config || {};
    const set = v.settings || {};
    return {
      ...c, status: serverStatus(v.status), settings: v.settings || null, mirror: v.mirror || null, console_url: v.console_url || '',
      pending_settings: !!v.pending_settings, game: set.game || '', game_title: set.title || '', creator_name: set.creator_name || '',
      // A host code server's request to the creator: {sent, status, reason, sent_at, last_error}.
      request: v.request || null,
    };
  });
  const ext = st.servers.find((s) => s.role === 'creator-external');
  st.paths = { root: raw.data_dir || '', export_dir: ext ? ext.export_dir || '' : '' };
  const cr = raw.creator;
  if (cr && (cr.roots || []).length) {
    const list = cr.list || {};
    const known = (cr.roots || []).map((k) => ({ kind: 'root', key: k, current: true }));
    if (cr.delegation && cr.delegation.key) known.push({ kind: 'publishing', key: cr.delegation.key, current: !cr.delegation.expired });
    st.keys = {
      has_root: !!cr.local_root, fingerprint: cr.fingerprint || '', recovery: (cr.recovery || []).length > 0, recovery_saved: !!cr.recovery_saved,
      delegation: cr.delegation || null, known_keys: known, key_change_at: list.key_change_served ? list.published_at || true : null, list,
    };
  } else {
    st.keys = cr ? { list: cr.list || {} } : {};
  }
  st.creator = cr || null;
  st.roles = raw.roles || {};
  st.wizard = raw.wizard && typeof raw.wizard === 'object' ? raw.wizard : null;
  return st;
}

// shortKey shows a long public key in a readable length.
export function shortKey(k) {
  const s = String(k || '');
  return s.length > 24 ? s.slice(0, 14) + '…' + s.slice(-6) : s;
}
