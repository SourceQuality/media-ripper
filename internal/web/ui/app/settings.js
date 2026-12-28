// Every setting, in plain groups, with search. The form stays in memory
// while other pages are open, so unsaved changes are not lost.
import { $, $$, esc, api, get, post, toast, ask, during, plural } from './lib.js';

const S = (key, label, type, more = {}) => ({ key, label, type, ...more });
const app = (kind, name) => [
  S(`arr.${kind}.enabled`, `Use ${name}`, 'bool', { basic: 1 }),
  S(`arr.${kind}.url`, 'Address', 'text', { basic: 1, hint: `Such as http://192.168.1.10:${kind === 'radarr' ? 7878 : 8989}` }),
  S(`arr.${kind}.api_key`, 'API key', 'secret', { basic: 1, hint: `In ${name}: Settings, General` }),
  S(`arr.${kind}.test`, 'Connection', 'app-test', { basic: 1, app: kind, hint: 'Also fills in the choices for the root folder and quality profile' }),
  S(`arr.${kind}.root_folder`, 'Root folder', 'text', { basic: 1, list: 1, hint: `The library folder, as ${name} sees it` }),
  S(`arr.${kind}.quality_profile`, 'Quality profile', 'text', { list: 1, hint: 'Leave empty for the first one' }),
  S(`arr.${kind}.add_missing`, kind === 'radarr' ? 'Add movies it does not have' : 'Add shows it does not have', 'bool'),
  S(`arr.${kind}.monitored`, 'Add them as monitored', 'bool', { hint: `${name} then looks for other releases of them too` }),
  S(`arr.${kind}.import_mode`, 'Staged files after the import', 'select', { options: [['move', 'Remove them'], ['copy', 'Keep them']] }),
  S(`arr.${kind}.path_map`, 'Path map', 'map', { wide: 1, hint: `One per line: path here = the same path as ${name} sees it` }),
];

// Types: text, secret, number, float, bool, duration, mode, select, lines
// (a list, one per line) and map (key = value lines); the rest are controls.
const SECTIONS = [
  { title: 'Discs and drives', groups: [
    { fields: [
      S('mode', 'When a disc goes in', 'select', { basic: 1, options: [['auto', 'Rip it'], ['manual', 'Wait for me to label its titles']], hint: 'You can also choose this for one disc, on the front page' }),
      S('drives', 'Drives', 'lines', { basic: 1, hint: 'One per line, such as /dev/sr0. Empty means every drive' }),
      S('poll_interval', 'Look for a disc every', 'duration', { hint: 'Such as 3s' }),
    ] },
    { title: 'The tray', fields: [
      S('eject.on_success', 'Open it when a disc is done', 'bool'),
      S('eject.after_rip', 'Open it as soon as the disc is read', 'bool', { hint: 'Copying and importing go on without the disc' }),
      S('eject.on_failure', 'Open it when a disc fails', 'bool'),
      S('eject.close_tray_on_start', 'Close it when Media Ripper starts', 'bool'),
      S('eject.rerip_same_disc', 'Rip discs again that were ripped before', 'bool'),
    ] },
  ] },
  { title: 'Library', groups: [
    { fields: [
      S('output.path', 'Library folder', 'text', { basic: 1, wide: 1 }),
      S('output.split_films', 'Movies on several discs', 'select', { basic: 1, options: [['join', 'Join the discs into one file'], ['parts', 'Keep one file per disc']], hint: 'Plex and Jellyfin play separate files as one movie. With Radarr the discs are always joined, because it keeps one file per movie' }),
      S('output.backup', 'Full copy of each disc', 'select', { basic: 1, options: [['off', 'Do not keep one'], ['also', 'Keep one next to the ripped titles'], ['only', 'Keep only the copy']], hint: '30 to 90 GB for a Blu-ray' }),
      S('output.backup_path', 'Folder for full copies', 'text', { wide: 1, hint: 'Leave empty for _backups in the library folder' }),
      S('output.overwrite', 'Replace files that are already there', 'bool', { hint: 'Otherwise the new file gets a number' }),
    ] },
    { title: 'Folders and names', fields: [
      S('output.movies_subdir', 'Movies folder', 'text'), S('output.tv_subdir', 'TV folder', 'text'), S('output.unidentified_subdir', 'Folder for unidentified discs', 'text'),
      S('output.movie_template', 'Movie file name', 'text', { wide: 1, hint: 'Parts you can use: {title} {year} {resolution} {source} {label} {date}' }),
      S('output.tv_template', 'Episode file name', 'text', { wide: 1, hint: 'Also {series} {season:02} {episode:02} {episode_title}' }),
      S('output.unidentified_template', 'File name for unidentified discs', 'text', { wide: 1, hint: 'Also {title_id}' }),
      S('output.dir_mode', 'Permissions of new folders', 'mode'), S('output.file_mode', 'Permissions of new files', 'mode'),
    ] },
    { title: 'Interrupted rips', fields: [
      S('workspace', 'Working folder', 'text', { hint: 'Discs are ripped here before they are copied to the library' }),
      S('output.resume', 'Carry on where a disc stopped', 'bool'), S('output.resume_max_age', 'Keep unfinished rips for', 'duration', { hint: 'Such as 72h' }),
      S('output.keep_workspace_on_error', 'Keep the working files of failed discs', 'bool'),
    ] },
  ] },
  { title: 'Choosing titles', groups: [
    { fields: [
      S('selection.languages', 'Languages to keep', 'lines', { basic: 1, hint: 'One per line, such as eng. Empty keeps every sound track and subtitle' }),
      S('selection.unidentified_strategy', 'On a disc it cannot identify', 'select', { options: [['longest', 'Rip the longest title'], ['all', 'Rip every title'], ['skip', 'Rip nothing']] }),
    ] },
    { title: 'Movies', fields: [
      S('selection.movie_runtime_tolerance', 'Length may differ from the listing by', 'duration', { hint: 'Such as 8m' }), S('selection.min_movie_duration', 'Shortest movie', 'duration'),
    ] },
    { title: 'Episodes', fields: [
      S('selection.tv_episode_tolerance', 'Length may differ by this share', 'float', { hint: '0.35 is 35%' }), S('selection.min_episode_duration', 'Shortest episode', 'duration'),
      S('selection.allow_double_episodes', 'Take double-length titles as two episodes', 'bool'),
    ] },
  ] },
  { title: 'Identifying discs', groups: [
    { fields: [
      S('metadata.tmdb_api_key', 'TMDB API key', 'secret', { basic: 1, hint: 'Optional when Radarr and Sonarr are set up' }),
      S('metadata.provider', 'Look titles up in', 'select', { options: [['auto', 'TMDB, then Radarr and Sonarr'], ['tmdb', 'TMDB only'], ['arr', 'Radarr and Sonarr only'], ['none', 'Nothing']] }),
      S('metadata.language', 'Language of titles', 'text', { hint: 'Such as en-US' }), S('metadata.timeout', 'Give up a lookup after', 'duration'),
      S('metadata.label_overrides', 'Disc labels it gets wrong', 'map', { wide: 1, hint: 'One per line: LABEL = what to search for' }),
    ] },
    { title: 'TheDiscDB', fields: [
      S('metadata.thediscdb.enabled', 'Use TheDiscDB', 'bool', { basic: 1, hint: 'Exact episode numbers, names and extras for the discs it knows' }),
      S('metadata.thediscdb.disc_folder', 'Keep what is needed to add a disc to it', 'select', { options: [['unmatched', 'For discs it does not know'], ['always', 'For every disc'], ['off', 'Never']], hint: 'A few MB per disc, read after the rip' }),
      S('metadata.thediscdb.repo', 'Catalogue on GitHub', 'text'), S('metadata.thediscdb.api', 'Address for exact disc matches', 'text', { wide: 1 }),
    ] },
    { title: 'Reading the title card', fields: [
      S('metadata.ocr.enabled', 'Read the film’s title from the picture', 'bool', { hint: 'For discs with useless labels. Takes a few minutes per disc' }),
      S('metadata.ocr.languages', 'Languages on screen', 'text', { hint: 'Tesseract codes, such as eng+deu' }),
      S('metadata.ocr.head_minutes', 'Minutes from the start', 'number'), S('metadata.ocr.tail_minutes', 'Minutes from the end', 'number'),
      S('metadata.ocr.frames_per_minute', 'Pictures per minute', 'number'), S('metadata.ocr.max_candidates', 'Titles to try', 'number'),
      S('metadata.ocr.timeout', 'Give up after', 'duration'), S('metadata.ocr.tesseract', 'Tesseract program', 'text'),
    ] },
  ] },
  { title: 'Radarr', groups: [{ fields: app('radarr', 'Radarr') }] },
  { title: 'Sonarr', groups: [{ fields: app('sonarr', 'Sonarr') }] },
  { title: 'Importing', groups: [{ fields: [
    S('arr.import_policy', 'Import without asking', 'select', { basic: 1, wide: 1, options: [['confident', 'Verified discs, and movies whose length matches'], ['verified', 'Only verified discs'], ['always', 'Every disc']], hint: 'Other discs wait on the front page for you to check their titles' }),
    S('arr.staging_subdir', 'Staging folder', 'text', { hint: 'In the library folder; files wait here for Radarr and Sonarr' }), S('arr.import_timeout', 'Give up an import after', 'duration'),
  ] }] },
  { title: 'Google Sheet', groups: [{ fields: [
    S('sheet.url', 'Link to your list of discs', 'secret', { basic: 1, wide: 1, hint: 'In the sheet: File, Share, Publish to web. Choose the tab with your list and Microsoft Excel (.xlsx), press Publish and paste the link. Media Ripper can only read the sheet. Anyone who has the link can read that tab' }),
    S('sheet.tab', 'Tab with the list', 'text', { basic: 1, hint: 'Its columns: a tick box, X or ?; the title; the year; the kind of disc by colour (green 4K, blue Blu-ray, grey DVD)' }),
    S('sheet.test', 'Try it', 'sheet-test', { basic: 1 }),
  ] }] },
  { title: 'Notifications', groups: [
    { title: 'Discord', fields: [
      S('notify.discord.application_id', 'Application ID', 'text', { basic: 1, hint: 'On your application’s General Information page at discord.com/developers' }),
      S('discord.invite', 'Your server', 'invite', { basic: 1, hint: 'Lets the bot see channels, send messages and embed links, nothing else' }),
      S('notify.discord.bot_token', 'Bot token', 'secret', { basic: 1, hint: 'On the application’s Bot page' }),
      S('notify.discord.channel_id', 'Channel ID', 'text', { basic: 1, hint: 'With Developer Mode on, right-click the channel and choose Copy Channel ID' }),
      S('discord.test', 'Test', 'notify-test', { basic: 1, hint: 'Sends to every place that is saved here' }),
      S('notify.discord.buttons', 'Buttons on messages', 'bool', { hint: 'Import, discard, cancel, eject and correct a title from Discord' }),
      S('notify.discord.allowed_users', 'Who may press them', 'lines', { hint: 'Discord user IDs, one per line. Empty means everyone in the channel' }),
      S('notify.discord.owner_channel_id', 'Second channel for technical messages', 'text', { hint: 'The first channel then gets only plain messages' }),
      S('notify.discord.webhook_url', 'Channel webhook, instead of a bot', 'secret', { wide: 1 }), S('notify.discord.owner_webhook_url', 'Webhook for technical messages', 'secret', { wide: 1 }),
    ] },
    { title: 'Elsewhere', fields: [
      S('notify.ntfy_url', 'ntfy address', 'text', { wide: 1, hint: 'Such as https://ntfy.sh/your-topic' }), S('notify.ntfy_token', 'ntfy token', 'secret'),
      S('notify.webhook_url', 'Webhook address', 'text', { wide: 1, hint: 'Gets every event as JSON' }),
    ] },
  ] },
  { title: 'MakeMKV', groups: [{ fields: [
    S('makemkv.key', 'Registration key', 'secret', { basic: 1, hint: 'Your own key, or the current beta key from the MakeMKV forum' }),
    S('makemkv.check_key', 'Tell me before a beta key runs out', 'bool', { basic: 1, hint: 'Looks up its last day on the MakeMKV forum, once a day' }),
    S('makemkv.min_length', 'Ignore titles shorter than (seconds)', 'number'), S('makemkv.retries', 'Tries after a read error', 'number'),
    S('makemkv.timeout', 'Give up a title after', 'duration'), S('makemkv.scan_timeout', 'Give up a scan after', 'duration'),
    S('makemkv.binary', 'MakeMKV program', 'text'), S('makemkv.settings_dir', 'Its settings folder', 'text', { hint: 'Leave empty for ~/.MakeMKV' }),
    S('makemkv.write_settings', 'Let Media Ripper write its settings', 'bool'), S('makemkv.extra_args', 'Extra arguments', 'lines', { hint: 'One per line' }),
  ] }] },
  { title: 'After ripping', groups: [{ fields: [
    S('postprocess.mode', 'Before a file is delivered', 'select', { options: [['remux', 'Set its title and drop other languages'], ['none', 'Do nothing'], ['custom', 'Run my command']], hint: 'The picture and sound are never re-encoded unless your command does it' }),
    S('postprocess.tool', 'Tool', 'select', { options: [['auto', 'Whichever is installed'], ['mkvmerge', 'mkvmerge'], ['ffmpeg', 'ffmpeg']] }),
    S('postprocess.set_title', 'Write the title into the file', 'bool'), S('postprocess.timeout', 'Give up after', 'duration'),
    S('postprocess.custom_command', 'My command', 'lines', { wide: 1, hint: 'One argument per line. {input}, {output} and {title} are filled in' }), S('postprocess.custom_extension', 'File extension it writes', 'text'),
  ] }] },
  { title: 'Sign-in and access', groups: [
    { fields: [
      S('auth.enabled', 'Ask for a password', 'bool', { hint: 'Turn this off only on a network nobody else can reach' }), S('auth.username', 'User name', 'text', { basic: 1 }),
      S('auth.password', 'Change password', 'password', { basic: 1, wide: 1 }),
      S('auth.token', 'Token for scripts and Prometheus', 'token', { basic: 1, wide: 1, hint: 'Sent as Authorization: Bearer, then the token' }),
    ] },
    { title: 'Address and certificate', fields: [
      S('web.enabled', 'This web page', 'bool', { hint: 'Without it, settings can only be changed in the config file' }), S('web.listen', 'Listen on', 'text', { hint: 'Such as :8080' }),
      S('web.tls', 'HTTPS', 'select', { options: [['auto', 'With a certificate made here'], ['files', 'With my certificate'], ['off', 'Off']] }),
      S('web.tls_hosts', 'Other names for this machine', 'lines', { hint: 'For the certificate, one per line, such as a Tailscale name' }),
      S('web.tls_info', 'Certificate in use', 'tls', { wide: 1 }),
      S('web.tls_cert', 'My certificate file', 'text', { wide: 1 }), S('web.tls_key', 'My key file', 'text', { wide: 1 }),
    ] },
  ] },
  { title: 'Updates and logs', groups: [{ fields: [
    S('updates.check', 'Tell me about new versions', 'bool'), S('updates.repo', 'GitHub repository', 'text'), S('updates.token', 'GitHub token', 'secret', { hint: 'Needed while the repository is private; read access is enough' }),
    S('log.level', 'Log detail', 'select', { options: [['debug', 'Everything'], ['info', 'Normal'], ['warn', 'Warnings'], ['error', 'Errors only']] }), S('log.format', 'Log format', 'select', { options: [['text', 'Text'], ['json', 'JSON']] }),
  ] }] },
  { title: 'Setup check', check: true, groups: [] },
];
const FIELDS = SECTIONS.flatMap(s => s.groups.flatMap(g => g.fields));
const CONTROLS = new Set(['app-test', 'sheet-test', 'invite', 'notify-test', 'password', 'token', 'tls']);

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
    case 'secret': { const is = state.secrets[f.key]; return `<span class="actions"><input class="grow" type="password" ${at} autocomplete="new-password" placeholder="${is ? 'Saved. Type to replace it' : ''}">${is && !locked ? `<button type="button" data-clear="${f.key}">Remove</button>` : ''}</span>`; }
    case 'number': return `<input type="number" step="1" ${at} value="${v ?? ''}">`;
    case 'float': return `<input type="number" step="0.01" min="0" max="1" ${at} value="${v ?? ''}">`;
    case 'app-test': return `<span class="actions"><button type="button" data-test="${f.app}">Test connection</button><span role="status" class="small"></span></span>`;
    case 'sheet-test': return '<span class="actions"><button type="button" data-sheet-test>Read the list</button><span role="status" class="small"></span></span>';
    case 'invite': return `<a class="btn" ${at} target="_blank" rel="noopener">Add the bot to a server</a>`;
    case 'notify-test': return '<span class="actions"><button type="button" data-notify>Send a test message</button><span role="status" class="small"></span></span>';
    case 'tls': return state.tls ? `<span class="small">${state.tls.mode === 'auto' ? 'Made on this machine' : 'From your files'}, valid until ${esc(new Date(state.tls.expires).toLocaleDateString())}. Its SHA-256 fingerprint, which should match the one your browser shows:<br><code>${esc(state.tls.fingerprint)}</code></span>` : '<span class="soft">HTTPS is off</span>';
    case 'password': return '<span class="actions"><input type="password" data-pw="old" placeholder="Current password" aria-label="Current password" autocomplete="current-password"><input type="password" data-pw="new" placeholder="New, 8 or more characters" aria-label="New password" autocomplete="new-password"><button type="button" data-pw="save">Change password</button></span>';
    case 'token': { const is = state.secrets['auth.api_token_hash']; return `<span class="actions"><button type="button" data-token="new">${is ? 'Replace token' : 'Create token'}</button>${is ? '<button type="button" data-token="revoke">Revoke token</button>' : ''}</span><code data-token="value"></code>`; }
    default: return `<input type="text" ${at} value="${esc(v)}"${f.list ? ` list="${fid(f.key)}-list"` : ''}>${f.list ? `<datalist id="${fid(f.key)}-list"></datalist>` : ''}`;
  }
};
const needsRestart = key => state.restart_required.some(r => key === r || key.startsWith(r + '.'));
const field = f => {
  const locked = state.env.includes(f.key), bool = f.type === 'bool', tag = CONTROLS.has(f.type) || f.type === 'secret' ? 'div' : 'label';
  const name = `<span class="name"${f.type === 'secret' ? ` id="${fid(f.key)}-name"` : ''}>${esc(f.label)}${locked ? '<span class="flag" title="Set by an environment variable, so it cannot be changed here">set outside</span>' : ''}${needsRestart(f.key) ? '<span class="flag">restart to apply</span>' : ''}</span>`;
  const c = control(f, read(state.config, f.key), locked);
  return `<${tag} class="field${f.wide ? ' wide' : ''}${bool ? ' bool' : ''}" data-field="${f.key}"${f.basic ? '' : ' data-more'}>${bool ? c + name : name + c}${f.hint ? `<span class="hint">${esc(f.hint)}</span>` : ''}</${tag}>`;
};

const build = () => {
  root = document.createElement('div');
  root.className = 'stack';
  root.innerHTML = `<h1>Settings</h1><div class="settings">
    <nav aria-label="Settings"><input type="search" placeholder="Find a setting" aria-label="Find a setting"><div class="list">${SECTIONS.map(s => `<a href="#/settings/${slug(s.title)}" data-sec="${slug(s.title)}">${esc(s.title)}</a>`).join('')}</div>
      <label class="check"><input type="checkbox" data-all${all ? ' checked' : ''}> Show every setting</label></nav>
    <form autocomplete="off">${SECTIONS.map(s => `<section data-section="${slug(s.title)}"${s.groups.length || s.check ? '' : ' hidden'}>
      ${s.check ? `<div class="panel" data-group><h2>Setup check</h2><p>Looks at everything a rip depends on, using the saved settings.</p><div class="actions"><button type="button" class="primary" data-check>Check now</button></div><ul class="checks" aria-live="polite"></ul></div>`
        : s.groups.map((g, i) => `<div class="panel" data-group><h2>${esc(g.title || s.title)}</h2><div class="fields">${g.fields.map(field).join('')}</div></div>`).join('')}
      <p class="soft" data-none hidden>Nothing here needs your attention. Turn on “Show every setting” to see the rest.</p></section>`).join('')}
      <p class="panel quiet" data-nohit hidden>No setting matches.</p>
      <div class="savebar" hidden><span class="grow" role="status"></span><button type="button" data-undo>Undo changes</button><button type="submit" class="primary">Save</button></div></form></div>`;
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
  }
  $('[data-nohit]', root).hidden = !q || hits > 0;
  $$('[data-sec]', root).forEach(a => !q && a.dataset.sec === cur ? a.setAttribute('aria-current', 'true') : a.removeAttribute('aria-current'));
};

const invite = () => {
  const id = el('notify.discord.application_id').value.trim(), a = el('discord.invite');
  if (id) a.href = `https://discord.com/oauth2/authorize?client_id=${encodeURIComponent(id)}&scope=bot&permissions=19456`; else a.removeAttribute('href');
  a.setAttribute('aria-disabled', String(!id));
};

const load = async () => { state = await get('/api/config'); cleared = new Set(); };
const rebuild = async parent => { const at = root?.parentNode || parent; const old = root; build(); if (at) old ? old.replaceWith(root) : at.append(root); tell(); };

const wire = () => {
  const form = $('form', root);
  form.oninput = () => { invite(); bar(); };
  form.onsubmit = e => {
    e.preventDefault();
    during($('.savebar .primary', root), 'Saving…', async () => {
      const r = await api('PUT', '/api/config', { config: collect(), clear_secrets: removed() });
      state = r; cleared = new Set();
      await rebuild();
      toast(r.restart_required.length ? 'Saved. Restart Media Ripper to apply the settings marked “restart to apply”.' : 'Saved.');
    });
  };
  $('[data-undo]', root).onclick = async () => { cleared = new Set(); await rebuild(); };
  $('nav input[type=search]', root).oninput = arrange;
  $('[data-all]', root).onchange = e => { all = e.target.checked; try { localStorage.setItem('mr-settings-advanced', all ? '1' : '0'); } catch { /* private window */ } arrange(); };
  // Choosing a section ends the search.
  $$('[data-sec]', root).forEach(a => a.addEventListener('click', () => { $('nav input[type=search]', root).value = ''; section = a.dataset.sec; arrange(); }));
  $$('[data-clear]', root).forEach(b => b.onclick = () => { const i = el(b.dataset.clear); cleared.add(b.dataset.clear); i.value = ''; i.placeholder = 'Removed when you save'; b.remove(); bar(); });
  $$('[data-test]', root).forEach(b => b.onclick = async () => {
    const kind = b.dataset.test, out = b.nextElementSibling;
    b.disabled = true; out.className = 'small soft'; out.textContent = 'Connecting…';
    try {
      const r = await post(`/api/arr/${kind}/test`, { url: el(`arr.${kind}.url`).value, api_key: el(`arr.${kind}.api_key`).value });
      out.className = 'small good'; out.textContent = `Connected, version ${r.version}`;
      const fill = (key, list) => { $('#' + fid(key) + '-list', root).innerHTML = list.map(x => `<option value="${esc(x)}">`).join(''); };
      fill(`arr.${kind}.root_folder`, r.root_folders); fill(`arr.${kind}.quality_profile`, r.quality_profiles);
      const folder = el(`arr.${kind}.root_folder`);
      if (!folder.value && r.root_folders.length === 1) { folder.value = r.root_folders[0]; bar(); }
    } catch (e) { out.className = 'small bad'; out.textContent = e.message; }
    b.disabled = false;
  });
  $('[data-sheet-test]', root).onclick = async e => {
    const b = e.currentTarget, out = b.nextElementSibling;
    if (removed().includes('sheet.url')) { out.className = 'small care'; out.textContent = 'Paste a link first.'; return; }
    b.disabled = true; out.className = 'small soft'; out.textContent = 'Reading…';
    try {
      const r = await post('/api/checklist/test', { url: el('sheet.url').value, tab: el('sheet.tab').value });
      out.className = 'small good'; out.textContent = `Found ${plural(r.rows, 'disc')}, ${r.ripped} ticked${r.colours ? '' : '. This link has no cell colours, so 4K, Blu-ray and DVD cannot be told apart. Publish it as Microsoft Excel (.xlsx) for that'}.`;
    } catch (x) { out.className = 'small bad'; out.textContent = x.message; }
    b.disabled = false;
  };
  $('[data-notify]', root).onclick = async e => {
    const b = e.currentTarget, out = b.nextElementSibling;
    if (dirty()) { out.className = 'small care'; out.textContent = 'Save your changes first.'; return; }
    b.disabled = true; out.className = 'small soft'; out.textContent = 'Sending…';
    try { await post('/api/notify/test'); out.className = 'small good'; out.textContent = 'Sent.'; } catch (x) { out.className = 'small bad'; out.textContent = x.message; }
    b.disabled = false;
  };
  const pw = n => $(`[data-pw="${n}"]`, root);
  pw('save').onclick = () => during(pw('save'), 'Changing…', async () => {
    await post('/api/auth/password', { current: pw('old').value, password: pw('new').value });
    pw('old').value = pw('new').value = '';
    toast('Password changed. Other browsers are signed out.');
  });
  $('[data-token="new"]', root).onclick = async e => {
    const b = e.currentTarget;
    if (state.secrets['auth.api_token_hash'] && !await ask('Replace the token?', 'Anything that uses the old one stops working.', 'Replace token', true)) return;
    during(b, '', async () => { const r = await post('/api/auth/token'); state.secrets['auth.api_token_hash'] = true; $('[data-token="value"]', root).textContent = r.token; toast('Copy the token now. It is not shown again.'); });
  };
  const revoke = $('[data-token="revoke"]', root);
  if (revoke) revoke.onclick = async () => {
    if (!await ask('Revoke the token?', 'Anything that uses it stops working.', 'Revoke token', true)) return;
    during(revoke, '', async () => { await api('DELETE', '/api/auth/token'); state.secrets['auth.api_token_hash'] = false; revoke.remove(); toast('Token revoked.'); });
  };
  const check = $('[data-check]', root);
  check.onclick = () => during(check, 'Checking…', async () => {
    const words = { ok: 'Works', warn: 'Look at', bad: 'Broken', off: 'Off', later: 'Not now' };
    $('.checks', root).innerHTML = (await get('/api/setup-check')).map(c => `<li><b class="${esc(c.state)}">${words[c.state]}</b><b>${esc(c.name)}</b><span>${esc(c.detail)}</span></li>`).join('');
  });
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
  view.innerHTML = '<p class="soft">Loading the settings…</p>';
  try {
    await load();
    if (!location.hash.startsWith('#/settings')) return;
    build(); view.replaceChildren(root); tell();
  } catch (e) { view.innerHTML = `<p class="note-box bad">${esc(e.message)}</p>`; }
};
export const leave = view => { if (root && view.contains(root)) root.remove(); if (root && !dirty()) root = null; };
