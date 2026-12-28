#!/usr/bin/env python3
"""List the files in the staging folder that Radarr and Sonarr do not have,
with what media-ripper recorded about each. It only reads: nothing is changed,
and no API key is printed. Run it on the ripper as the service's user:

    sudo -u media-ripper python3 staging-report.py [part of a title ...]

Files whose title holds one of the words given are listed in any case.
MR_CONFIG names the config file if it is not /etc/media-ripper/config.yaml.
"""
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

# The app has the file: the size is the same to the byte.
HAS = 'In Radarr or Sonarr'
EXTRA = 'Extras, or part of a film whose other discs are missing'
PART = 'Unfinished copies'
UNKNOWN = 'Not checked: Radarr or Sonarr did not answer'
RECORD = 'Not in Radarr or Sonarr, with a record in Media Ripper'
ORPHAN = 'Not in Radarr or Sonarr, without a record in Media Ripper'


def read_config(path):
    """Read the plain "key: value" lines of the YAML file."""
    root = {}
    stack = [(-1, root)]
    with open(path, encoding='utf-8') as f:
        for line in f:
            m = re.match(r'''( *)("[^"]*"|'[^']*'|[^\s#:"'{-][^:#]*):(?:\s+(.*))?$''', line.rstrip())
            if not m:
                continue
            depth, key, val = len(m.group(1)), m.group(2).strip('"\''), (m.group(3) or '').strip()
            while stack[-1][0] >= depth:
                stack.pop()
            if val[:1] in ('"', "'"):
                val = val[1:].split(val[0])[0]
            elif val[:1] in ('', '#', '{'):
                val = {}
            else:
                val = re.split(r'\s+#', val)[0].strip()
            stack[-1][1][key] = val
            if isinstance(val, dict):
                stack.append((depth, val))
    return root


conf = read_config(os.environ.get('MR_CONFIG') or '/etc/media-ripper/config.yaml')
arr = conf.get('arr') or {}
state = os.path.join(conf.get('workspace') or '/var/lib/media-ripper', 'state')
staging = os.path.join(conf['output']['path'], arr.get('staging_subdir') or '_incoming')
if not os.path.isdir(staging):
    sys.exit('Cannot read the staging folder %s' % staging)
sys.stdout.reconfigure(errors='replace')
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def api(app, call, **query):
    url = arr[app]['url'].rstrip('/') + '/api/v3' + call + '?' + urllib.parse.urlencode(query)
    req = urllib.request.Request(url, headers={'X-Api-Key': arr[app]['api_key'] or ''})
    for wait in (3, 10, 20, None):
        try:
            with opener.open(req, timeout=60) as r:
                return json.load(r)
        except urllib.error.HTTPError:
            raise
        except OSError as e:  # no connection: try again
            if wait is None:
                raise
            print('%s: %s, trying again' % (app, e), file=sys.stderr)
            time.sleep(wait)


def stored(name):
    try:
        with open(os.path.join(state, name), encoding='utf-8') as f:
            return json.load(f) or {}
    except FileNotFoundError:
        return {}


def norm(s):
    return re.sub(r'[^a-z0-9]', '', s.lower())


def gb(n):
    return '%.1f GB' % (n / 1e9)


# What the apps have.
titles, sizes, busy, down = {}, {}, {}, []
for app in ('radarr', 'sonarr'):
    if str((arr.get(app) or {}).get('enabled')).lower() not in ('true', 'yes', 'on'):
        continue
    try:
        for t in api(app, '/movie' if app == 'radarr' else '/series'):
            files = [t['movieFile']] if t.get('movieFile') else []
            if app == 'sonarr' and (t.get('statistics') or {}).get('episodeFileCount'):
                files = api(app, '/episodefile', seriesId=t['id'])
            name = '%s (%s)' % (t['title'], t.get('year'))
            entry = (app.title(), name, files)
            for key in (('tmdb', app, t.get('tmdbId') or -1), ('tvdb', app, t.get('tvdbId') or -1), ('name', norm(name))):
                titles[key] = entry
            for f in files:
                sizes.setdefault(f['size'], []).append((app, name, f['path']))
        for c in api(app, '/command'):
            if c['name'] == 'ManualImport' and c['status'] in ('queued', 'started'):
                for f in c['body'].get('files') or []:
                    busy[re.split(r'[/\\]', f['path'])[-1]] = '%s: import %s' % (app.title(), c['status'])
    except Exception as e:
        down.append('%s did not answer: %s' % (app.title(), e))

# What media-ripper has recorded. The newest line of a disc counts.
history = {}
try:
    with open(os.path.join(state, 'history.jsonl'), encoding='utf-8') as f:
        for line in f:
            try:
                r = json.loads(line)
            except ValueError:
                continue
            history[r.get('id')] = r
except FileNotFoundError:
    pass
by_path = {}
for review, records in ((True, stored('reviews.json')), (False, history)):
    for r in records.values():
        for o in r.get('outputs') or []:
            by_path.setdefault(o['path'], []).append((review, r, o))
waiting = {p['path'] for f in stored('filmsets.json').values() for p in f.get('parts') or []}
ripped = {p: d for d in stored('discs.json').values() for p in d.get('outputs') or []}

folders = {}


def on_disk(app, path, size):
    """Say what is wrong with a file the app lists, if anything."""
    d = re.sub(r'[/\\][^/\\]*$', '', path)
    if (app, d) not in folders:
        try:
            found = api(app, '/filesystem', path=d, includeFiles='true', allowFoldersWithoutTrailingSlashes='true')
            folders[app, d] = {(f['path'], f.get('size')) for f in found['files']}
        except Exception as e:
            return '(its disk was not checked: %s)' % e
    return '' if (path, size) in folders[app, d] else 'GONE from its disk'


def report(rel, st, hits, bad, have, recs, path):
    print('\n%s\n  %s, changed %s' % (rel, gb(st.st_size), time.strftime('%Y-%m-%d %H:%M', time.localtime(st.st_mtime))))
    for (app, title, p), why in zip(hits, bad):
        print('  %s has this file as %s: %s %s' % (app.title(), title, p, why))
    if not hits and have:
        others = ', '.join('another file of ' + gb(f['size']) for f in have[2][:3])
        print('  %s has the title %s with %s' % (have[0], have[1], others or 'no file'))
    elif not hits and not down:
        print('  Title not found in Radarr or Sonarr')
    if os.path.basename(rel) in busy:
        print('  ' + busy[os.path.basename(rel)])
    for review, r, o in recs:
        i = r.get('identity') or {}
        print('  Record %s: %s, disc "%s", %s (%s), tmdb %s' % (
            r['id'], 'waits for review' if review else r.get('stage'), r.get('label'), i.get('title'), i.get('year'), i.get('tmdb_id')))
        print('    %s%s' % (o.get('import') or 'import: nothing recorded',
                            '' if o['size'] == st.st_size else ', recorded size ' + gb(o['size'])))
        for w in [r.get('error')] + (r.get('warnings') or []):
            if w:
                print('    ' + w[:300])
    if not recs and path in ripped:
        print('  No record. The disc "%s" counts as ripped (%s)' % (ripped[path].get('label'), ripped[path].get('ripped_at', '')[:10]))
    elif not recs:
        print('  No record')


count, wanted = {}, [norm(a) for a in sys.argv[1:]]
for top, dirs, names in os.walk(staging):
    dirs.sort()
    for n in sorted(names):
        path = os.path.join(top, n)
        rel, st, recs = os.path.relpath(path, staging), os.stat(path), by_path.get(path) or []
        if st.st_size < 1e6 and not recs:
            continue
        title = norm(rel.split(os.sep)[0])
        hits = sizes.get(st.st_size) or []
        bad = [on_disk(app, p, st.st_size) for app, _, p in hits]
        who = next((r['identity'] for _, r, _ in recs if r.get('identity')), {})
        app = 'sonarr' if who.get('kind') == 'tv' else 'radarr'
        have = titles.get(('tmdb', app, who.get('tmdb_id'))) or titles.get(('tvdb', app, who.get('tvdb_id'))) or titles.get(('name', title))
        renamed = bool(hits) and title not in [norm(t) for _, t, _ in hits]
        if any(not why.startswith('GONE') for why in bad):
            group = HAS
        elif path in waiting or rel.startswith(('_extras' + os.sep, '_parts' + os.sep)):
            group = EXTRA
        elif n.endswith('.part'):
            group = PART
        elif down:
            group = UNKNOWN
        else:
            group = RECORD if recs else ORPHAN
        c = count.setdefault(group, [0, 0])
        c[0] += 1
        c[1] += st.st_size
        if group in (RECORD, ORPHAN) or renamed or any(w in norm(rel) for w in wanted):
            report(rel, st, hits, bad, have, recs, path)

print('\n' + '\n'.join(down + ['%5d files %8.2f TB  %s' % (c[0], c[1] / 1e12, g) for g, c in sorted(count.items())]))
