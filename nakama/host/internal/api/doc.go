// Package api is ikemen-host's JSON API on 127.0.0.1:<UI port> (spec §2.4.6), used by the web
// UI and, through the same handlers, by the command line.
//
// # Auth
//
// The supervisor binds the UI port before anything else and writes run/supervisor.json (pid,
// port, a 32-byte control secret; 0600). The browser opens /launch?t=<one-time token, 60 s>,
// which sets the session cookie ikh_<port> (HttpOnly, SameSite=Strict, Path=/, 12 h idle) and
// redirects to /. Every request needs the cookie and Host 127.0.0.1:<port> or localhost:<port>;
// every POST, PUT and DELETE and GET /api/events also need Origin http://127.0.0.1:<port> (or
// localhost, or no Origin with Sec-Fetch-Site: same-origin) and X-Ikemen-Host: 1. A second
// ikemen-host gets a launch token from GET /api/launch?nonce=<16 bytes hex> with the header
// X-Ikemen-Proof = hex(HMAC-SHA256(secret, "ikemen-host/handoff-client/v1\0" || nonce)); the
// answer {token, mac} is accepted only when mac = HMAC-SHA256(secret,
// "ikemen-host/handoff-server/v1\0" || nonce || token). Every response carries
// Content-Security-Policy: default-src 'self'; frame-ancestors 'none', X-Content-Type-Options:
// nosniff and Referrer-Policy: no-referrer.
//
// The browser's EventSource cannot send X-Ikemen-Host, so the UI reads GET /api/events with
// fetch (same origin, the header set, credentials "same-origin") and parses the
// "event:"/"data:" lines from the response body's stream.
//
// # Answers
//
// JSON in and out; errors are {error, detail} with an HTTP status. Secrets are never returned,
// except the Nakama console password (POST /api/servers/{id}/console-password) and the key
// files a key operation makes.
//
//	GET    /api/state                       State: host config, servers (config, status, settings summary,
//	                                        mirror state), machine components, creator keys and list, roles,
//	                                        wizard.json, autostart, wake lock, UPnP, system (this computer for
//	                                        the first step), releases_url, duckdns_token_saved, update
//	GET    /api/events                      server-sent events (Event): status, log, job, progress, step,
//	                                        requests (a host code request arrived or was decided)
//	POST   /api/quit                        stop the supervisor
//	GET    /api/wizard                      {state: WizardState, steps: FlowSteps}
//	DELETE /api/wizard                      start the wizard over
//	POST   /api/wizard/{step}               StepResult {ok, checks:[{id,label,ok,warn,detail}], data}
//	GET    /api/fs/list?path=               {path, parent, dirs, separator, roots}: folders only
//	GET    /api/programs                    [ProgramView]
//	POST   /api/programs/install            {program: nakama|postgresql|caddy|all, version}
//	POST   /api/programs/use                {program, path}
//	POST   /api/servers/{id}/start|stop|restart|backup|console-password
//	GET    /api/servers/{id}/settings       {game, build, title, nakama_version, ranking, ranked_rules, ranked_env}
//	GET    /api/servers/{id}/logs?component=postgres|nakama|caddy|relay|ddns|supervisor|host&n=
//	GET    /api/ranking/describe?server=    rankcheck.Describe JSON
//	POST   /api/ranking/check               {server, ranking, ranked_rules, ranked_env} -> {ok, problems, lines}
//	POST   /api/ranking/save                {server, ranking, ranked_rules, ranked_env, publish}
//	POST   /api/ranking/preview             {server, game, ranking}: the server's ikemen_ranking_preview
//	POST   /api/ranked-reset                {server, game, confirm: "RESET <game>"}
//	GET    /api/ports?server=&check=1       StepResult with the forwards, firewall, gateway and checks
//	POST   /api/ports/upnp                  {enable}
//	POST   /api/autostart                   {enable} -> StepResult
//	POST   /api/settings/host               {wake_lock, update_check, ui_port, server, auto_apply_settings}
//	POST   /api/settings                    the same (the UI's Settings page); ui_port must be 1024-65535 and free
//	POST   /api/update-check                UpdateInfo {current, latest, newer, url, checked_at} (asks GitHub once)
//	GET    /api/settings/pending?server=    {pending, review: regional.PendingInfo}
//	POST   /api/settings/apply-pending      {server, digest, accept_custom_modules}
//	POST   /api/invites                     {server, region, label, lock_region, note, days} -> InviteAnswer
//	GET    /api/invites                     [creator.InviteRecord]
//	DELETE /api/invites/{id}
//	POST   /api/approve/check               {code} -> creator.ApprovalReport
//	POST   /api/approve/accept              {code, allow_names} -> {seq, servers}
//	POST   /api/hostcodes                   {server, note, uses, days, regions:[{id,label}]} -> HostCodeAnswer
//	GET    /api/hostcodes                   [creator.HostCodeRecord] (status open|used_up|expired|cancelled)
//	DELETE /api/hostcodes/{id}              cancel a host code
//	GET    /api/requests                    RequestsAnswer {requests: [creator.HostRequest], pending,
//	                                        inbox_port, caddy_snippet}; event "requests" when one arrives
//	POST   /api/requests/{id}/check         -> creator.ApprovalReport
//	POST   /api/requests/{id}/accept        {allow_names} -> {seq, servers}
//	POST   /api/requests/{id}/decline       {reason}: at most 200 characters, shown to the host
//	GET    /api/hosts                       [creator.HostStatus]
//	POST   /api/hosts/{id}/pause|resume|remove
//	POST   /api/publish                     {export_dir} -> {seq, servers, export_files}
//	POST   /api/join/parse                  {code, fingerprint_prefix} | {game_folder, host_code} -> regional.InviteSummary
//	POST   /api/join/setup                  {code, fingerprint_prefix | game_folder, host_code, ...regional.JoinAnswers}
//	                                        (again from the same invite: updates that server)
//	POST   /api/join/consent                {server, consent}
//	POST   /api/join/send                   {server, consent} -> regional.RequestState (host code servers)
//	GET    /api/join/request?server=[&check=1] -> regional.RequestState
//	GET    /api/join/reply?server=          {code}
//	POST   /api/join/replace-creator        {server, code, fingerprint, confirm: "REPLACE"}
//	POST   /api/game/inspect|write-profile|write-local-profile|add-menu-items|install-engine|zip
//	                                        {dir, server, items, engine: EngineAnswers, zip: ZipAnswers}
//	GET    /api/key                         {keys, creator: CreatorView, note}
//	POST   /api/key/setup                   {passphrase, recovery_passphrase, keep_root, recovery_skip,
//	                                        recovery_skip_understood, recovery_saved} -> StepResult
//	POST   /api/key/root                    {passphrase} -> root.ikkey (attachment)
//	POST   /api/key/recovery                {passphrase} -> a new recovery .ikkey when none exists
//	POST   /api/key/delegate                {passphrase, file?, days, recovery_file?, recovery_passphrase?}
//	POST   /api/key/import                  multipart {file, passphrase?} (or JSON, files in base64)
//	POST   /api/key/recover                 multipart {recovery_file, recovery_passphrase, revoke..., new_root,
//	                                        new_passphrase} -> {new_root_file}
//	POST   /api/key/revoke-publishing       {passphrase, file?, recovery_file?, recovery_passphrase?}
//	POST   /api/key/add-root                {passphrase?, file?, recovery_file?, recovery_passphrase?, new_passphrase}
//
// # The wizard
//
// Each flow (creator, external = list only, join = regional host) is a list of steps
// (FlowSteps). A step's body is any part of Answers plus "flow" (the first step names it),
// "check" and the Secrets fields (token, root_passphrase, recovery_passphrase); the answers are
// merged into wizard.json (never the secrets) and the step's checks and action run. With
// "check": true a step only checks: it downloads, starts, writes and saves nothing (not even
// wizard.json), so the UI's Check button is always safe. A real post that passes sets
// wizard.json "step" (the UI resumes after it; the flow is finished when it is the last step).
// The web UI's scripts (web/js) send exactly these bodies; TestWebUICallsAreRouted and
// TestWebUIFlowsMatchAPI keep the scripts and the API in step, and TestLiveUI drives the real
// program the way the pages do. The CLI's setup
// commands send the whole answers file to every step, so the UI and the CLI make the same
// servers. The steps and what they do:
//
//	computer   system, admin rights, disk space, data folder, Smart App Control, QuickWAN (wan_ip)
//	programs   install or use Nakama, PostgreSQL, Caddy (programs, program_paths)
//	game       inspect, or start/update the game folder from the fork (game_dir, engine)
//	identity   game, build, title, creator_name, region, region_label, server_id
//	ranking    ranking, ranked_rules, ranked_env checked by the server modules
//	public     public {kind duckdns|domain|vps|test, name, sub, host, port, alt_port} + token
//	ports      ports {caddy_https, caddy_http, relay, ui}, relay, upnp: forwards and firewall
//	start      creator: the server, its modules bundle and settings; started when the supervisor runs
//	           join: the server from the invite (accept_custom_modules, publish_consent), started
//	autostart  autostart (copies ikemen-host into <root>/bin first)
//	keys       root_key, recovery_key + passphrases: the creator keys and the first signed list;
//	           data holds root_file and recovery_file (base64) to save
//	profile    write_game_profile, add_menu_items, write_local_profile
//	zip        zip {android_apk, platforms, out_dir, exclude, profile_id}
//	existing   existing (creator.ExternalAnswers): the list-only creator's server
//	export     the export folder and whether the web server serves the latest list
//	invite     invite, fingerprint: the invite checked (typed fingerprint first); with
//	           join_mode "host_code": game_folder, host_code: the invite fetched from the
//	           creator's site and vouched for by the game folder's keys (changing join_mode
//	           starts the join setup over)
//	server     server_id, region, region_label, server_name, operator (a host code's regions only)
//	reply      publish_consent: the reply code (data.code); host code mode: the request sent
//	           (data.request), or data.send_failed and the reply code is the fallback
//
// A key change (recovery, revoked publishing key) stays the served list until the next list
// change; the UI and the key commands show KeyChangeNote.
package api
