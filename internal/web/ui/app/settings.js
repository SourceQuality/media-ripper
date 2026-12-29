// Every setting, in plain groups, with search. The form stays in memory
// while other pages are open, so unsaved changes are not lost.
import { $, $$, esc, api, get, post, toast, ask, during, dialog, plural, cap, canInstall, updateState } from './lib.js';

const S = (key, label, type, more = {}) => ({ key, label, type, ...more });
const app = (kind, name) => [
  S(`arr.${kind}.enabled`, 'Enable', 'bool', { basic: 1 }),
  S(`arr.${kind}.url`, 'Address', 'text', { basic: 1, hint: `e.g. http://192.168.1.10:${kind === 'radarr' ? 7878 : 8989}` }),
  S(`arr.${kind}.api_key`, 'API key', 'secret', { basic: 1, hint: `In ${name}: Settings, General` }),
  S(`arr.${kind}.test`, 'Connection', 'app-test', { basic: 1, app: kind, hint: 'Also loads root folders and quality profiles' }),
  S(`arr.${kind}.root_folder`, 'Root folder', 'text', { basic: 1, list: 1, hint: `Library path in ${name}` }),
  S(`arr.${kind}.quality_profile`, 'Quality profile', 'text', { list: 1, hint: 'Default: first profile' }),
  S(`arr.${kind}.add_missing`, kind === 'radarr' ? 'Add missing movies' : 'Add missing shows', 'bool'),
  S(`arr.${kind}.monitored`, 'Add as monitored', 'bool', { hint: `${name} will also search for releases` }),
  S(`arr.${kind}.import_mode`, 'Staging files after import', 'select', { options: [['move', 'Delete'], ['copy', 'Keep']] }),
  S(`arr.${kind}.path_map`, 'Path mapping', 'map', { wide: 1, hint: `One per line: local path = ${name} path` }),
];

// Types: text, secret, number, float, bool, duration, mode, select, lines
// (a list, one per line) and map (key = value lines); the rest are controls.
const SECTIONS = [
  { title: 'Setup check', check: true, groups: [] },
  { title: 'Drives', groups: [
    { fields: [
      S('mode', 'Default mode', 'select', { basic: 1, options: [['auto', 'Rip automatically'], ['manual', 'Label first']], hint: 'Can be changed per disc on the Drives page' }),
      S('drives', 'Drives', 'lines', { basic: 1, hint: 'One per line, e.g. /dev/sr0. Blank: all drives' }),
      S('drive_names', 'Drive names', 'map', { basic: 1, hint: 'One per line, e.g. /dev/sr0 = Top drive' }),
      S('poll_interval', 'Disc check interval', 'duration', { hint: 'e.g. 3s' }),
    ] },
    { title: 'Tray', fields: [
      S('eject.on_success', 'Eject when finished', 'bool'),
      S('eject.after_rip', 'Eject after ripping', 'bool', { hint: 'Before copying and importing' }),
      S('eject.on_failure', 'Eject on failure', 'bool'),
      S('eject.close_tray_on_start', 'Close tray on startup', 'bool'),
      S('eject.rerip_same_disc', 'Re-rip known discs', 'bool'),
    ] },
  ] },
  { title: 'Library', groups: [
    { fields: [
      S('output.path', 'Library folder', 'text', { basic: 1, wide: 1 }),
      S('output.split_films', 'Multi-disc movies', 'select', { basic: 1, options: [['join', 'Join into one file'], ['parts', 'Keep one file per disc']], hint: 'Always joined when Radarr is enabled' }),
      S('output.backup', 'Disc backup', 'select', { basic: 1, options: [['off', 'Off'], ['also', 'Backup and rip'], ['only', 'Backup only']], hint: '30 to 90 GB per Blu-ray' }),
      S('output.backup_path', 'Backup folder', 'text', { wide: 1, hint: 'Default: _backups in the library folder' }),
      S('output.overwrite', 'Overwrite existing files', 'bool', { hint: 'If off, a number is added to the new file name' }),
    ] },
    { title: 'File naming', fields: [
      S('output.movies_subdir', 'Movies folder', 'text'), S('output.tv_subdir', 'TV folder', 'text'), S('output.unidentified_subdir', 'Unidentified folder', 'text'),
      S('output.movie_template', 'Movie format', 'text', { wide: 1, hint: 'Tokens: {title} {year} {edition} {resolution} {source} {label} {date}' }),
      S('output.tv_template', 'Episode format', 'text', { wide: 1, hint: 'Also: {series} {season:02} {episode:02} {episode_title}' }),
      S('output.unidentified_template', 'Unidentified format', 'text', { wide: 1, hint: 'Also: {title_id}' }),
      S('output.dir_mode', 'Folder permissions', 'mode'), S('output.file_mode', 'File permissions', 'mode'),
    ] },
    { title: 'Working files', fields: [
      S('workspace', 'Working folder', 'text', { hint: 'Temporary storage for rips' }),
      S('output.resume', 'Resume interrupted rips', 'bool'), S('output.resume_max_age', 'Keep unfinished rips for', 'duration', { hint: 'e.g. 72h' }),
      S('output.keep_workspace_on_error', 'Keep files from failed rips', 'bool'),
    ] },
  ] },
  { title: 'Title selection', groups: [
    { fields: [
      S('selection.languages', 'Languages', 'lines', { basic: 1, hint: 'Audio and subtitles, one per line, e.g. eng. Blank: all' }),
      S('selection.unidentified_strategy', 'Unidentified discs', 'select', { options: [['longest', 'Rip longest title'], ['all', 'Rip all titles'], ['skip', 'Skip']] }),
    ] },
    { title: 'Movies', fields: [
      S('selection.movie_runtime_tolerance', 'Runtime tolerance', 'duration', { hint: 'e.g. 8m' }), S('selection.min_movie_duration', 'Minimum length', 'duration'),
    ] },
    { title: 'Episodes', fields: [
      S('selection.tv_episode_tolerance', 'Runtime tolerance', 'float', { hint: '0.35 = 35%' }), S('selection.min_episode_duration', 'Minimum length', 'duration'),
      S('selection.allow_double_episodes', 'Allow double episodes', 'bool'),
      S('selection.episode_version', 'Episode version', 'select', { basic: 1, options: [['with_intro', 'With intro'], ['no_intro', 'Without intro']], hint: 'For discs that have both' }),
    ] },
  ] },
  { title: 'Metadata', groups: [
    { fields: [
      S('metadata.tmdb_api_key', 'TMDB API key', 'secret', { basic: 1, hint: 'Optional with Radarr and Sonarr. This product uses the TMDB API but is not endorsed or certified by TMDB.' }),
      S('metadata.provider', 'Provider', 'select', { options: [['auto', 'TMDB, then Radarr and Sonarr'], ['tmdb', 'TMDB only'], ['arr', 'Radarr and Sonarr only'], ['none', 'None']] }),
      S('metadata.language', 'Language', 'text', { hint: 'e.g. en-US' }), S('metadata.timeout', 'Lookup timeout', 'duration'),
      S('metadata.label_overrides', 'Label overrides', 'map', { wide: 1, hint: 'One per line: LABEL = search title' }),
    ] },
    { title: 'TheDiscDB', fields: [
      S('metadata.thediscdb.enabled', 'Enable', 'bool', { basic: 1, hint: 'Episode numbers, names and extras for listed discs' }),
      S('metadata.thediscdb.disc_folder', 'Save submission data', 'select', { options: [['unmatched', 'Unlisted discs'], ['always', 'All discs'], ['off', 'Off']], hint: 'A few MB per disc' }),
      S('metadata.thediscdb.repo', 'GitHub repository', 'text'), S('metadata.thediscdb.api', 'API URL', 'text', { wide: 1 }),
    ] },
    { title: 'Title card OCR', fields: [
      S('metadata.ocr.enabled', 'Enable', 'bool', { hint: 'Identifies discs without a usable label. Takes a few minutes' }),
      S('metadata.ocr.languages', 'Languages', 'text', { hint: 'Tesseract codes, e.g. eng+deu' }),
      S('metadata.ocr.head_minutes', 'Minutes from the start', 'number'), S('metadata.ocr.tail_minutes', 'Minutes from the end', 'number'),
      S('metadata.ocr.frames_per_minute', 'Frames per minute', 'number'), S('metadata.ocr.max_candidates', 'Maximum candidates', 'number'),
      S('metadata.ocr.timeout', 'Timeout', 'duration'), S('metadata.ocr.tesseract', 'Tesseract path', 'text'),
    ] },
  ] },
  { title: 'Radarr', groups: [{ fields: app('radarr', 'Radarr') }] },
  { title: 'Sonarr', groups: [{ fields: app('sonarr', 'Sonarr') }] },
  { title: 'Import', groups: [{ fields: [
    S('arr.import_policy', 'Automatic import', 'select', { basic: 1, wide: 1, options: [['confident', 'Verified discs and movies with matching runtime'], ['verified', 'Verified discs only'], ['always', 'All discs']], hint: 'Other discs need review' }),
    S('arr.staging_subdir', 'Staging folder', 'text', { hint: 'Inside the library folder' }), S('arr.import_timeout', 'Import timeout', 'duration', { hint: 'Extended for large files' }),
  ] }] },
  { title: 'Google Sheet', groups: [{ fields: [
    S('sheet.url', 'Sheet link', 'secret', { basic: 1, wide: 1, hint: 'File, Share, Publish to web. Select the tab and Microsoft Excel (.xlsx). Read-only. Anyone with the link can view the tab' }),
    S('sheet.tab', 'Tab', 'text', { basic: 1, hint: 'Columns: checkbox, X or ?; title; year; format by colour (green 4K, blue Blu-ray, gray DVD)' }),
    S('sheet.test', 'Test', 'sheet-test', { basic: 1 }),
  ] }] },
  { title: 'Notifications', groups: [
    { title: 'Discord', fields: [
      S('notify.discord.application_id', 'Application ID', 'text', { basic: 1, hint: 'discord.com/developers, General Information' }),
      S('discord.invite', 'Bot invite', 'invite', { basic: 1, hint: 'Permissions: view channels, send messages, embed links, attach files' }),
      S('notify.discord.bot_token', 'Bot token', 'secret', { basic: 1, hint: 'discord.com/developers, Bot' }),
      S('notify.discord.channel_id', 'Channel ID', 'text', { basic: 1, hint: 'Developer Mode: right-click the channel, Copy Channel ID' }),
      S('discord.test', 'Test', 'notify-test', { basic: 1, hint: 'Sends to all configured targets' }),
      S('notify.discord.buttons', 'Message buttons', 'bool', { hint: 'Import, discard, cancel, eject, change title' }),
      S('notify.discord.panel', 'LCD panel', 'bool', { hint: 'Player display in messages. Requires Attach Files permission' }),
      S('notify.discord.allowed_users', 'Allowed users', 'lines', { hint: 'User IDs, one per line. Blank: everyone in the channel' }),
      S('notify.discord.owner_channel_id', 'Admin channel ID', 'text', { hint: 'Errors and technical details go here instead of the main channel' }),
      S('notify.discord.webhook_url', 'Webhook URL (instead of a bot)', 'secret', { wide: 1 }), S('notify.discord.owner_webhook_url', 'Admin webhook URL', 'secret', { wide: 1 }),
    ] },
    { title: 'Other', fields: [
      S('notify.ntfy_url', 'ntfy URL', 'text', { wide: 1, hint: 'e.g. https://ntfy.sh/your-topic' }), S('notify.ntfy_token', 'ntfy token', 'secret'),
      S('notify.webhook_url', 'Webhook URL', 'text', { wide: 1, hint: 'Receives all events as JSON' }),
    ] },
  ] },
  { title: 'MakeMKV', groups: [{ fields: [
    S('makemkv.key', 'Registration key', 'secret', { basic: 1, hint: 'Purchased key or current beta key' }),
    S('makemkv.check_key', 'Beta key expiry alerts', 'bool', { basic: 1, hint: 'Checks the MakeMKV forum daily' }),
    S('makemkv.min_length', 'Minimum title length (seconds)', 'number'), S('makemkv.retries', 'Read retries', 'number'),
    S('makemkv.timeout', 'Rip timeout', 'duration'), S('makemkv.scan_timeout', 'Scan timeout', 'duration'),
    S('makemkv.binary', 'makemkvcon path', 'text'), S('makemkv.settings_dir', 'Settings folder', 'text', { hint: 'Default: ~/.MakeMKV' }),
    S('makemkv.write_settings', 'Manage MakeMKV settings', 'bool'), S('makemkv.extra_args', 'Extra arguments', 'lines', { hint: 'One per line' }),
  ] }] },
  { title: 'Post-processing', groups: [{ fields: [
    S('postprocess.mode', 'Mode', 'select', { options: [['remux', 'Remux'], ['none', 'None'], ['custom', 'Custom command']], hint: 'Remux sets the title and removes other languages. No re-encoding' }),
    S('postprocess.tool', 'Tool', 'select', { options: [['auto', 'Auto'], ['mkvmerge', 'mkvmerge'], ['ffmpeg', 'ffmpeg']] }),
    S('postprocess.set_title', 'Set title tag', 'bool'), S('postprocess.timeout', 'Timeout', 'duration'),
    S('postprocess.custom_command', 'Custom command', 'lines', { wide: 1, hint: 'One argument per line. Tokens: {input} {output} {title}' }), S('postprocess.custom_extension', 'Output extension', 'text'),
  ] }] },
  { title: 'Security', groups: [
    { fields: [
      S('auth.enabled', 'Require sign-in', 'bool', { hint: 'If off, anyone on the network has full access' }), S('auth.username', 'User name', 'text', { basic: 1 }),
      S('auth.password', 'Change password', 'password', { basic: 1, wide: 1 }),
      S('auth.token', 'API token', 'token', { basic: 1, wide: 1, hint: 'Header: Authorization: Bearer <token>' }),
    ] },
    { title: 'Web server', fields: [
      S('web.enabled', 'Web interface', 'bool', { hint: 'If off, settings can only be changed in the config file' }), S('web.listen', 'Listen address', 'text', { hint: 'e.g. :8080' }),
      S('web.tls', 'HTTPS', 'select', { options: [['auto', 'Self-signed certificate'], ['files', 'Custom certificate'], ['off', 'Off']] }),
      S('web.tls_hosts', 'Additional hostnames', 'lines', { hint: 'For the self-signed certificate, one per line' }),
      S('web.tls_info', 'Current certificate', 'tls', { wide: 1 }),
      S('web.tls_cert', 'Certificate file', 'text', { wide: 1 }), S('web.tls_key', 'Key file', 'text', { wide: 1 }),
    ] },
  ] },
  { title: 'Updates and logging', groups: [{ fields: [
    S('updates.version', 'Version', 'update', { basic: 1, wide: 1 }),
    S('updates.check', 'Check for updates', 'bool', { basic: 1 }), S('updates.auto', 'Install updates automatically', 'bool', { basic: 1, hint: 'When no disc is in a drive' }),
    S('updates.repo', 'GitHub repository', 'text'), S('updates.token', 'GitHub token', 'secret', { hint: 'Required for a private repository. Read access only' }),
    S('log.level', 'Log level', 'select', { options: [['debug', 'Debug'], ['info', 'Info'], ['warn', 'Warning'], ['error', 'Error']] }), S('log.format', 'Log format', 'select', { options: [['text', 'Text'], ['json', 'JSON']] }),
  ] }] },
];
const FIELDS = SECTIONS.flatMap(s => s.groups.flatMap(g => g.fields));
const CONTROLS = new Set(['app-test', 'sheet-test', 'invite', 'notify-test', 'password', 'token', 'tls', 'update']);

const slug = t => t.toLowerCase().replace(/[^a-z0-9]+/g, '-');
const fid = key => 'f-' + key.replace(/\./g, '-');
const read = (o, key) => key.split('.').reduce((x, k) => x?.[k], o);
const write = (o, key, v) => { const ks = key.split('.'), last = ks.pop(); for (const k of ks) o = o[k] ??= {}; o[last] = v; };

let state = null, root = null, baseline = '', cleared = new Set(), tell = () => {}, section = '';
let all = false;
try { all = localStorage.getItem('mr-settings-advanced') === '1'; } catch { /* private window */ }

// ---- the form ----

const control = (f, v, locked) => {
  const at = `id="${fid(f.key)}"${locked ? ' disabled' : ''}`;
  switch (f.type) {
    case 'bool': return `<input type="checkbox" ${at}${v ? ' checked' : ''}>`;
    case 'select': return `<select ${at}>${f.options.map(([o, n]) => `<option value="${o}"${o === v ? ' selected' : ''}>${esc(n)}</option>`).join('')}</select>`;
    case 'lines': return `<textarea ${at} rows="${Math.max(2, (v || []).length + 1)}">${esc((v || []).join('\n'))}</textarea>`;
    case 'map': { const l = Object.entries(v || {}).map(([k, x]) => `${k} = ${x}`); return `<textarea ${at} rows="${Math.max(2, l.length + 1)}">${esc(l.join('\n'))}</textarea>`; }
    case 'secret': { const is = state.secrets[f.key]; return `<span class="actions"><input class="grow" type="password" ${at} autocomplete="new-password" placeholder="${is ? 'Saved' : ''}">${is && !locked ? `<button type="button" data-clear="${f.key}">Remove</button>` : ''}</span>`; }
    case 'number': return `<input type="number" step="1" ${at} value="${v ?? ''}">`;
    case 'float': return `<input type="number" step="0.01" min="0" max="1" ${at} value="${v ?? ''}">`;
    case 'app-test': return `<span class="actions"><button type="button" data-test="${f.app}">Test connection</button><span role="status" class="small"></span></span>`;
    case 'sheet-test': return '<span class="actions"><button type="button" data-sheet-test>Test</button><span role="status" class="small"></span></span>';
    case 'invite': return `<a class="btn" ${at} target="_blank" rel="noopener">Invite bot</a>`;
    case 'notify-test': return '<span class="actions"><button type="button" data-notify>Send test</button><span role="status" class="small"></span></span>';
    case 'update': return '<span class="actions" data-update><span></span><button type="button">Check now</button><button type="button" hidden>Install</button><span role="status" class="small"></span></span>';
    case 'tls': return state.tls ? `<span class="small">${state.tls.mode === 'auto' ? 'Self-signed' : 'Custom'}, expires ${esc(new Date(state.tls.expires).toLocaleDateString())}. SHA-256 fingerprint:<br><code>${esc(state.tls.fingerprint)}</code></span>` : '<span class="soft">HTTPS is off</span>';
    case 'password': return '<span class="actions"><input type="password" data-pw="old" placeholder="Current password" aria-label="Current password" autocomplete="current-password"><input type="password" data-pw="new" placeholder="New password (8+ characters)" aria-label="New password" autocomplete="new-password"><button type="button" data-pw="save">Change password</button></span>';
    case 'token': { const is = state.secrets['auth.api_token_hash']; return `<span class="actions"><button type="button" data-token="new">${is ? 'Replace token' : 'Create token'}</button>${is ? '<button type="button" data-token="revoke">Revoke token</button>' : ''}</span><code data-token="value"></code>`; }
    default: return `<input type="text" ${at} value="${esc(v)}"${f.list ? ` list="${fid(f.key)}-list"` : ''}>${f.list ? `<datalist id="${fid(f.key)}-list"></datalist>` : ''}`;
  }
};
const needsRestart = key => state.restart_required.some(r => key === r || key.startsWith(r + '.'));
const field = f => {
  const locked = state.env.includes(f.key), bool = f.type === 'bool', tag = CONTROLS.has(f.type) || f.type === 'secret' ? 'div' : 'label';
  const name = `<span class="name"${f.type === 'secret' ? ` id="${fid(f.key)}-name"` : ''}>${esc(f.label)}${locked ? '<span class="flag" title="Set by an environment variable">read-only</span>' : ''}${needsRestart(f.key) ? '<span class="flag">restart required</span>' : ''}</span>`;
  const c = control(f, read(state.config, f.key), locked);
  return `<${tag} class="field${f.wide ? ' wide' : ''}${bool ? ' bool' : ''}" data-field="${f.key}"${f.basic ? '' : ' data-more'}>${bool ? c + name : name + c}${f.hint ? `<span class="hint">${esc(f.hint)}</span>` : ''}</${tag}>`;
};

const build = () => {
  root = document.createElement('div');
  root.className = 'stack';
  root.innerHTML = `<h1>Settings</h1><div class="settings">
    <nav aria-label="Settings"><label class="f"><span>Search settings</span><input type="search"></label><div class="list">${SECTIONS.map(s => `<a href="#/settings/${slug(s.title)}" data-sec="${slug(s.title)}">${esc(s.title)}</a>`).join('')}</div>
      <label class="check"><input type="checkbox" data-all${all ? ' checked' : ''}> Show advanced</label></nav>
    <form autocomplete="off">${SECTIONS.map(s => `<section data-section="${slug(s.title)}"${s.groups.length || s.check ? '' : ' hidden'}>
      ${s.check ? `<div class="stack" data-group><h2 class="h1s" data-verdict role="status">Checking…</h2><div class="actions"><button type="button" data-check>Run again</button><span class="soft small" data-checked></span></div><ul class="checks"></ul></div>`
        : s.groups.map((g, i) => `<div class="panel" data-group><h2>${esc(g.title || s.title)}</h2><div class="fields">${g.fields.map(field).join('')}</div></div>`).join('')}
      <p class="soft" data-none hidden>Advanced settings only</p></section>`).join('')}
      <p class="panel quiet" data-nohit hidden>No matches</p>
      <div class="savebar" hidden><span class="grow" role="status"></span><button type="button" data-undo>Discard changes</button><button type="submit" class="primary">Save</button></div>
      <div class="savebar" data-restart hidden><span class="grow" role="status"></span><button type="button">Cancel</button><button type="button" class="primary">Restart</button></div></form></div>`;
  for (const f of FIELDS.filter(f => f.type === 'secret')) $('#' + fid(f.key), root)?.setAttribute('aria-labelledby', fid(f.key) + '-name');
  baseline = JSON.stringify(collect());
  wire(); invite(); arrange();
};

const el = key => $('#' + fid(key), root);
const collect = () => {
  const out = JSON.parse(JSON.stringify(state.config));
  for (const f of FIELDS) {
    if (CONTROLS.has(f.type) || state.env.includes(f.key)) continue;
    const e = el(f.key), t = e.value;
    write(out, f.key, f.type === 'bool' ? e.checked
      : f.type === 'lines' ? t.split('\n').map(x => x.trim()).filter(Boolean)
      : f.type === 'map' ? Object.fromEntries(t.split('\n').map(l => [l.slice(0, l.indexOf('=')).trim(), l.slice(l.indexOf('=') + 1).trim(), l.indexOf('=') > 0]).filter(x => x[2]).map(x => x.slice(0, 2)))
      : f.type === 'number' ? parseInt(t, 10) || 0 : f.type === 'float' ? parseFloat(t) || 0 : f.type === 'secret' ? t : t.trim());
  }
  return out;
};
// removed are the secrets to forget: a new one typed after Remove replaces the
// old one instead.
const removed = () => [...cleared].filter(k => !el(k).value.trim());
const changes = () => {
  if (!root) return 0;
  const was = JSON.parse(baseline), is = collect();
  return FIELDS.filter(f => !CONTROLS.has(f.type) && JSON.stringify(read(was, f.key)) !== JSON.stringify(read(is, f.key))).length + removed().length;
};
export const dirty = () => changes() > 0;

const bar = () => {
  const n = changes();
  $('.savebar', root).hidden = !n;
  if (n) $('.savebar [role=status]', root).textContent = plural(n, 'unsaved change');
  showRestart();
  tell();
};

// arrange shows one section, or every setting that matches the search.
const arrange = () => {
  const q = $('nav input[type=search]', root).value.trim().toLowerCase();
  const cur = SECTIONS.some(s => slug(s.title) === section) ? section : slug(SECTIONS[0].title);
  let hits = 0;
  for (const sec of $$('[data-section]', root)) {
    let any = false;
    for (const g of $$('[data-group]', sec)) {
      const fields = $$('[data-field]', g);
      for (const f of fields) f.hidden = q ? !(f.textContent + ' ' + f.dataset.field).toLowerCase().includes(q) : !all && 'more' in f.dataset;
      g.hidden = fields.length ? fields.every(f => f.hidden) : !!q;
      any ||= !g.hidden;
    }
    sec.hidden = q ? !any : sec.dataset.section !== cur;
    $('[data-none]', sec).hidden = !!q || any;
    if (!sec.hidden) hits++;
    if (!sec.hidden && $('[data-check]', sec)) runCheck();
  }
  $('[data-nohit]', root).hidden = !q || hits > 0;
  $$('[data-sec]', root).forEach(a => !q && a.dataset.sec === cur ? a.setAttribute('aria-current', 'true') : a.removeAttribute('aria-current'));
};

const invite = () => {
  const id = el('notify.discord.application_id').value.trim(), a = el('discord.invite');
  if (id) a.href = `https://discord.com/oauth2/authorize?client_id=${encodeURIComponent(id)}&scope=bot&permissions=52224`; else a.removeAttribute('href');
  a.setAttribute('aria-disabled', String(!id));
};

const load = async () => { state = await get('/api/config'); cleared = new Set(); };
const rebuild = async parent => { const at = root?.parentNode || parent; const old = root; build(); if (at) old ? old.replaceWith(root) : at.append(root); tell(); };

// What the server said last. The page is told every two seconds, and text
// that is written again loses its selection.
let status = {};
const put = (e, text) => { if (e.textContent !== text) e.textContent = text; };
export const show = s => {
  if (state && status.started && s.started !== status.started) state.restart_required = [];
  status = s;
  if (root) { showUpdate(); showRestart(); }
};

// showRestart offers the restart that some of the saved settings need.
const showRestart = () => {
  const box = $('[data-restart]', root), r = status.restart, waiting = r?.state === 'waiting', [cancel, go] = $$('button', box);
  box.hidden = !(r || state.restart_required.length) || changes() > 0;
  put($('[role=status]', box), !r ? 'Restart required' : waiting ? `Restart waiting: ${r.busy}` : r.state === 'failed' ? `Restart failed: ${r.error}` : 'Restarting…');
  cancel.hidden = !waiting;
  go.hidden = r?.state === 'restarting';
  if (!('busy' in go.dataset)) put(go, waiting ? 'Restart now' : 'Restart');
};
const after = busy => {
  if (busy === 'disc in drive') return 'The disc is read again after the restart.';
  if (busy === 'labels needed') return 'Unsaved labels will be lost.';
  if (busy === 'next disc mode set') return 'It will be reset.';
  if (busy !== 'rip in progress' && busy !== 'copying') return '';
  if (!state.config.output.resume || state.restart_required.includes('workspace')) return 'Unfinished titles will be lost.';
  return 'It resumes after the restart.' + (busy === 'copying' ? '' : ' The current title starts over.');
};
const whenBusy = busy => new Promise(done => {
  const d = dialog(`<h2>Restart now?</h2><p>${esc(cap(busy))}. ${after(busy)}</p>
    <div class="actions end"><button data-close>Cancel</button><button data-pick="wait">Restart when idle</button><button class="primary" data-pick="now">Restart now</button></div>`, 'ask');
  let pick = null;
  $$('[data-pick]', d).forEach(b => b.onclick = () => { pick = { [b.dataset.pick]: true }; d.close(); });
  d.addEventListener('close', () => done(pick));
});
const restart = async () => {
  let r = await post('/api/restart', { now: status.restart?.state === 'waiting' });
  if (r.state === 'busy') {
    const pick = await whenBusy(r.busy);
    if (!pick) return;
    r = await post('/api/restart', pick);
  }
  status.restart = r;
  status.next_url = r.next_url || status.next_url;
};

// showUpdate keeps the version row current; none is what to say without an update.
const showUpdate = none => {
  const row = $('[data-update]', root), u = status.update;
  const [version, state] = $$('span', row), install = $$('button', row)[1];
  put(version, status.version || '');
  install.hidden = !canInstall(u);
  if (u || none || state.dataset.tag) put(state, u ? [`${u.tag} available`, updateState(u)].filter(Boolean).join('. ') : none || '');
  state.className = u?.error ? 'small bad' : 'small'; state.dataset.tag = u?.tag || '';
};

const wire = () => {
  const form = $('form', root);
  form.oninput = () => { invite(); bar(); };
  form.onsubmit = e => {
    e.preventDefault();
    during($('.savebar .primary', root), 'Saving…', async () => {
      const r = await api('PUT', '/api/config', { config: collect(), clear_secrets: removed() });
      state = r; cleared = new Set();
      await rebuild();
      toast('Saved');
    });
  };
  $('[data-undo]', root).onclick = async () => { cleared = new Set(); await rebuild(); };
  $('nav input[type=search]', root).oninput = arrange;
  $('[data-all]', root).onchange = e => { all = e.target.checked; try { localStorage.setItem('mr-settings-advanced', all ? '1' : '0'); } catch { /* private window */ } arrange(); };
  // Choosing a section ends the search.
  $$('[data-sec]', root).forEach(a => a.addEventListener('click', () => { $('nav input[type=search]', root).value = ''; section = a.dataset.sec; arrange(); }));
  $$('[data-clear]', root).forEach(b => b.onclick = () => { const i = el(b.dataset.clear); cleared.add(b.dataset.clear); i.value = ''; i.placeholder = 'Will be removed on save'; b.remove(); bar(); });
  $$('[data-test]', root).forEach(b => b.onclick = async () => {
    const kind = b.dataset.test, out = b.nextElementSibling;
    b.disabled = true; out.className = 'small soft'; out.textContent = 'Connecting…';
    try {
      const r = await post(`/api/arr/${kind}/test`, { url: el(`arr.${kind}.url`).value, api_key: el(`arr.${kind}.api_key`).value });
      out.className = 'small good'; out.textContent = `Connected (${r.version})`;
      const fill = (key, list) => { $('#' + fid(key) + '-list', root).innerHTML = list.map(x => `<option value="${esc(x)}">`).join(''); };
      fill(`arr.${kind}.root_folder`, r.root_folders); fill(`arr.${kind}.quality_profile`, r.quality_profiles);
      const folder = el(`arr.${kind}.root_folder`);
      if (!folder.value && r.root_folders.length === 1) { folder.value = r.root_folders[0]; bar(); }
    } catch (e) { out.className = 'small bad'; out.textContent = e.message; }
    b.disabled = false;
  });
  $('[data-sheet-test]', root).onclick = async e => {
    const b = e.currentTarget, out = b.nextElementSibling;
    if (removed().includes('sheet.url')) { out.className = 'small care'; out.textContent = 'Enter a link.'; return; }
    b.disabled = true; out.className = 'small soft'; out.textContent = 'Reading…';
    try {
      const r = await post('/api/checklist/test', { url: el('sheet.url').value, tab: el('sheet.tab').value });
      out.className = 'small good'; out.textContent = `${plural(r.rows, 'disc')}, ${r.ripped} checked off${r.colours ? '' : '. No cell colours, so disc formats are unknown. Publish as Microsoft Excel (.xlsx).'}`;
    } catch (x) { out.className = 'small bad'; out.textContent = x.message; }
    b.disabled = false;
  };
  $('[data-notify]', root).onclick = async e => {
    const b = e.currentTarget, out = b.nextElementSibling;
    if (dirty()) { out.className = 'small care'; out.textContent = 'Save changes first.'; return; }
    b.disabled = true; out.className = 'small soft'; out.textContent = 'Sending…';
    try { await post('/api/notify/test'); out.className = 'small good'; out.textContent = 'Sent'; } catch (x) { out.className = 'small bad'; out.textContent = x.message; }
    b.disabled = false;
  };
  const [look, install] = $$('[data-update] button', root);
  look.onclick = () => during(look, 'Checking…', async () => { const u = await post('/api/update/check'); status.update = u; showUpdate('Up to date'); });
  install.onclick = () => during(install, '', async () => { const u = await post('/api/update/install'); status.update = u; showUpdate(); });
  showUpdate();
  const [cancel, go] = $$('[data-restart] button', root);
  // The button that was pressed may be gone afterwards; the keyboard stays here.
  const press = (b, fn) => async () => { await during(b, '', fn); showRestart(); if (document.activeElement === document.body) [go, cancel].find(x => !x.hidden)?.focus(); };
  go.onclick = press(go, restart);
  cancel.onclick = press(cancel, async () => { const r = await api('DELETE', '/api/restart'); status.restart = r; });
  showRestart();
  const pw = n => $(`[data-pw="${n}"]`, root);
  pw('save').onclick = () => during(pw('save'), 'Changing…', async () => {
    await post('/api/auth/password', { current: pw('old').value, password: pw('new').value });
    pw('old').value = pw('new').value = '';
    toast('Password changed. Other sessions signed out.');
  });
  $('[data-token="new"]', root).onclick = async e => {
    const b = e.currentTarget;
    if (state.secrets['auth.api_token_hash'] && !await ask('Replace token?', 'The old token will stop working.', 'Replace token', true)) return;
    during(b, '', async () => { const r = await post('/api/auth/token'); state.secrets['auth.api_token_hash'] = true; $('[data-token="value"]', root).textContent = r.token; toast('Copy the token now. It will not be shown again.'); });
  };
  const revoke = $('[data-token="revoke"]', root);
  if (revoke) revoke.onclick = async () => {
    if (!await ask('Revoke token?', 'Clients using it will lose access.', 'Revoke', true)) return;
    during(revoke, '', async () => { await api('DELETE', '/api/auth/token'); state.secrets['auth.api_token_hash'] = false; revoke.remove(); toast('Token revoked'); });
  };
  $('[data-check]', root).onclick = () => { checked = null; runCheck(); };
};

// ---- the setup check ----

// Where the settings behind each line are.
const ABOUT = [[/^MakeMKV/, 'MakeMKV'], [/^(Drives|\/dev)/, 'Drives'], [/folder|Multi-disc/, 'Library'], [/^Radarr/, 'Radarr'], [/^Sonarr/, 'Sonarr'], [/sheet|list/i, 'Google Sheet'], [/^(Identifying|Metadata|TheDiscDB|Title card)/, 'Metadata'], [/^(Notif|Discord)/, 'Notifications']];
const WORDS = { ok: 'OK', warn: 'Warning', bad: 'Error', off: 'Off', later: 'Skipped' };
let checked = null, checking = false;
const runCheck = async () => {
  if (checking || checked === root) return;
  checking = true;
  const btn = $('[data-check]', root), say = $('[data-verdict]', root), mine = checked = root;
  btn.disabled = true;
  say.textContent = 'Checking…';
  try {
    const list = await get('/api/setup-check'), n = st => list.filter(c => c.state === st).length, bad = n('bad'), warn = n('warn');
    say.textContent = [bad && plural(bad, 'error'), warn && plural(warn, 'warning')].filter(Boolean).join(', ') || 'All checks passed';
    $('[data-checked]', mine).textContent = `Last run ${new Date().toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })}`;
    $('.checks', mine).innerHTML = list.map(c => {
      const to = ABOUT.find(([test]) => test.test(c.name))?.[1];
      return `<li><b class="${esc(c.state)}">${WORDS[c.state] || esc(c.state)}</b><b>${esc(c.name)}</b><span>${esc(cap(c.detail))}</span>${to ? `<a href="#/settings/${slug(to)}" aria-label="Settings of ${esc(c.name)}">Settings</a>` : ''}</li>`;
    }).join('');
  } catch (e) { say.textContent = `Check failed: ${e.message}`; }
  btn.disabled = false; checking = false;
};

// ---- coming and going ----

export const enter = async (view, sec, changed) => {
  tell = changed; section = sec;
  if (root && dirty()) {
    if (!view.contains(root)) view.replaceChildren(root);
    arrange();
    return;
  }
  if (root && view.contains(root)) { arrange(); return; }
  view.innerHTML = '<p class="soft">Loading…</p>';
  try {
    await load();
    if (!location.hash.startsWith('#/settings')) return;
    build(); view.replaceChildren(root); tell();
  } catch (e) { view.innerHTML = `<p class="note-box bad">${esc(e.message)}</p>`; }
};
export const leave = view => { if (root && view.contains(root)) root.remove(); if (root && !dirty()) root = null; };
