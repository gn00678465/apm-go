import argparse, concurrent.futures, ctypes, datetime, hashlib, os, pathlib, re, shutil, struct, subprocess, sys, urllib.request

HERE = pathlib.Path(__file__).resolve().parent
MODEL = HERE.parent / 'model'
ROOT = pathlib.Path(subprocess.check_output(['git', '-C', str(HERE), 'rev-parse', '--show-toplevel'], text=True).strip())
JAR_URL = 'https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar'
JAR_SHA256 = '936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88'
CACHE = pathlib.Path(os.environ.get('XDG_CACHE_HOME') or pathlib.Path.home() / '.cache') / 'apm-go-verify' / 'tla2tools-1.7.4.jar'
WINDOWS = os.name == 'nt'

HOLDS, KNOWN, CAUGHT = 'holds', 'known finding', 'caught'
LOCK_LOST = 'the lock write fails or the run is killed'
BUNDLE_PROPERTIES = ['UserFileKept', 'NothingAbandoned', 'InstalledIsDeclared', 'OneOwner', 'BundleFilesStay']
CHECKS = [
    ('runs-that-finish', 'never', 'none', ['UserFileKept', 'NothingAbandoned', 'InstalledIsDeclared'], HOLDS),
    ('a-step-fails-and-the-lock-is-written', 'a step fails', 'none', ['UserFileKept', 'NothingAbandoned', 'InstalledIsDeclared'], HOLDS),
    ('lock-write-fails-or-killed-declared', LOCK_LOST, 'none', ['InstalledIsDeclared'], HOLDS),
    ('lock-write-fails-or-killed-user-file', LOCK_LOST, 'none', ['UserFileKept'], KNOWN),
    ('lock-write-fails-or-killed-abandoned', LOCK_LOST, 'none', ['NothingAbandoned'], KNOWN),
    ('killed-inside-a-write', 'anywhere', 'none', ['NothingAbandoned'], KNOWN),
    ('broken-guard', 'never', 'placeFile always writes', ['UserFileKept'], CAUGHT),
    ('broken-hash', 'never', 'RemoveDeployedFiles skips the hash', ['UserFileKept'], CAUGHT),
    ('broken-record', 'never', 'install does not record what it writes', ['NothingAbandoned'], CAUGHT),
    ('broken-manifest', 'never', 'install leaves apm.yml when the lock is unchanged', ['InstalledIsDeclared'], CAUGHT),
    ('broken-uninstall-order', 'a step fails', 'uninstall writes apm.yml first', ['UserFileKept'], CAUGHT),
    ('broken-failed-install', 'a step fails', 'a failed install does not write the lock', ['NothingAbandoned'], CAUGHT),
    ('bundle-runs-that-finish', 'never', 'none', BUNDLE_PROPERTIES, HOLDS),
    ('bundle-a-step-fails-and-the-lock-is-written', 'a step fails', 'none', BUNDLE_PROPERTIES, HOLDS),
    ('bundle-lock-write-fails-or-killed', LOCK_LOST, 'none', ['InstalledIsDeclared', 'OneOwner', 'BundleFilesStay'], HOLDS),
    ('bundle-broken-stale', 'never', "an install takes a bundle's file for a stale one", ['BundleFilesStay'], CAUGHT),
    ('bundle-broken-guard', 'never', 'a bundle writes over what is there', ['UserFileKept'], CAUGHT),
    ('bundle-broken-record', 'never', "a bundle's file is not recorded", ['NothingAbandoned'], CAUGHT),
    ('bundle-broken-owner', 'never', 'a path keeps two owners', ['OneOwner'], CAUGHT),
    ('bundle-broken-failed-install', 'a step fails', 'a failed bundle install does not write the lock', ['NothingAbandoned'], CAUGHT),
]

failures = []


def report(ok, text):
    print(('ok    ' if ok else 'FAIL  ') + text, flush=True)
    if not ok:
        failures.append(text)


def java():
    candidates = [os.environ.get('JAVA'), 'java']
    if shutil.which('mise'):
        home = subprocess.run(['mise', 'where', 'java@21'], capture_output=True, text=True).stdout.strip()
        candidates.append(str(pathlib.Path(home, 'bin', 'java')) if home else None)
    for c in filter(None, candidates):
        try:
            if subprocess.run([c, '-version'], capture_output=True).returncode == 0:
                return c
        except OSError:
            pass
    sys.exit('check: no working Java 11 or later; put java on PATH or set JAVA to its path')


def jar():
    if not CACHE.exists():
        CACHE.parent.mkdir(parents=True, exist_ok=True)
        part = CACHE.with_suffix('.part')
        urllib.request.urlretrieve(JAR_URL, part)
        part.replace(CACHE)
    if hashlib.sha256(CACHE.read_bytes()).hexdigest() != JAR_SHA256:
        sys.exit(f'check: {CACHE} is not the pinned tla2tools.jar; delete it and run again')
    return CACHE


def tlc(out, name, module, config):
    (out / f'{name}.cfg').write_text(config, encoding='utf-8')
    temp = out / f'tmp-{name}'
    temp.mkdir()
    cmd = [JAVA, '-XX:+UseParallelGC', f'-Djava.io.tmpdir={temp}', '-cp', str(JAR), 'tlc2.TLC', '-config', f'{name}.cfg',
           '-metadir', str(out / f'meta-{name}'), '-workers', '1', '-deadlock', f'{module}.tla']
    r = subprocess.run(cmd, cwd=out, capture_output=True, text=True, encoding='utf-8', errors='replace')
    log = r.stdout + r.stderr
    (out / f'{name}.log').write_text(log, encoding='utf-8')
    return log


def constants(stops, broken, bundle):
    return f'CONSTANTS\n  Stops = "{stops}"\n  Broken = "{broken}"\n  WithBundle = {str(bundle).upper()}\n'


def check_model(out, check):
    name, stops, broken, invariants, want = check
    states_only = [i for i in invariants if i != 'BundleFilesStay']
    log = tlc(out, name, 'DeployOwnership',
              'SPECIFICATION Spec\n' + constants(stops, broken, name.startswith('bundle-')) + 'INVARIANTS TypeOK ' + ' '.join(states_only)
              + ('\n' if states_only == invariants else '\nPROPERTIES BundleFilesStay\n'))
    broke = re.search(r'(?:Invariant|Action property) (\w+) is violated', log)
    passed = 'Model checking completed. No error has been found.' in log
    states = re.search(r'(\d+) distinct states found', log)
    steps = ' > '.join(re.findall(r'State \d+: <(\w+) line', log))
    if want == HOLDS:
        return passed, f'model {name}: {" and ".join(invariants)} hold in {states and states[1]} states' if passed else \
            f'model {name}: {broke[1] if broke else "TLC error"}; {steps}; read {out / (name + ".log")}'
    if broke and broke[1] == invariants[0]:
        label = 'known finding, still there' if want == KNOWN else f'broken variant "{broken}" is caught'
        return True, f'model {name}: {broke[1]} is violated ({label})\n      {steps}'
    if passed and want == KNOWN:
        return False, f'model {name}: {invariants[0]} holds now; the finding is fixed, so change KNOWN to HOLDS for it in CHECKS and drop it from SKILL.md'
    return False, f'model {name}: expected a violation of {invariants[0]}; read {out / (name + ".log")}'


AGENT = '---\nname: ag\ndescription: d\n---\nagent text {}\n'
FILES = {'verbatim': '.claude/agents/ag.md', 'converted': '.codex/agents/ag.toml'}
KEEP = '.claude/rules/keep.md'
MCP_CLEANUP_FAILS = 'install, MCP cleanup fails'
MCP_CONFIGS = {'verbatim': '.mcp.json', 'converted': '.codex/config.toml'}
MANIFEST = 'name: p\nversion: 1.0.0\ntargets:\n  - {}\ndependencies:\n  apm: []\n'
TARGETS = {'verbatim': 'claude', 'converted': 'codex'}


def write(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data if isinstance(data, bytes) else data.encode())


def package(project, name, content):
    write(project / name / 'apm.yml', f'name: {name}\nversion: 1.0.0\n')
    write(project / name / '.apm/instructions' / ('keep.instructions.md' if name == 'dep' else f'{name}.instructions.md'),
          '---\ndescription: d\napplyTo: "**"\n---\nkeep\n')
    agent = project / name / '.apm/agents/ag.agent.md'
    if content == 'nothing':
        agent.unlink(missing_ok=True)
    else:
        write(agent, AGENT.format(content))


def apm(project, *args):
    home = project.parent / (project.name + '.home')
    (home / 'tmp').mkdir(parents=True, exist_ok=True)
    env = {'PATH': os.environ['PATH'], 'HOME': str(home), 'USERPROFILE': str(home), 'APM_CONFIG_DIR': str(home / '.apm'),
           'TMP': str(home / 'tmp'), 'TEMP': str(home / 'tmp'), 'TMPDIR': str(home / 'tmp'), 'NO_COLOR': '1', 'TERM': 'dumb',
           'GIT_CEILING_DIRECTORIES': str(project.parent)}
    if WINDOWS:
        env['SYSTEMROOT'] = os.environ['SYSTEMROOT']
    return subprocess.run([str(BINARY), *args], cwd=project, env=env, stdin=subprocess.DEVNULL,
                          capture_output=True, text=True, encoding='utf-8', errors='replace')


def read(path):
    return path.read_bytes() if path.exists() else None


def references(work, kind):
    refs = {}
    for content in ('v1', 'v2', 'nothing'):
        project = work / f'reference-{kind}-{content}'
        write(project / 'apm.yml', MANIFEST.format(TARGETS[kind]))
        package(project, 'dep', content)
        r = apm(project, 'install', './dep')
        if r.returncode:
            sys.exit('check: the reference install failed:\n' + r.stdout + r.stderr)
        refs[content] = {name: read(project / rel) for name, rel in
                         (('lock', 'apm.lock.yaml'), ('manifest', 'apm.yml'), ('keep', KEEP), ('file', FILES[kind]))}
    return refs


def recorded(lock, rel):
    m = re.search(re.escape(rel) + r': (sha256:[0-9a-f]{64})', (lock or b'').decode())
    return m[1] if m else None


def drive(work, refs, number, row):
    kind, op, named, force, manifest, content, disk, lock = row
    project, file = work / f'row-{number}', FILES[kind]
    write(project / 'apm.yml', refs['v1']['manifest'] if manifest == 'declared' else MANIFEST.format(TARGETS[kind]))
    package(project, 'dep', content)
    if lock != 'no entry':
        source = refs['nothing' if lock == 'no path' else lock]
        write(project / 'apm.lock.yaml', source['lock'])
        if source['keep']:
            write(project / KEEP, source['keep'])
    contents = {'v1': refs['v1']['file'], 'v2': refs['v2']['file'], 'user': b'the user wrote this\n', 'cut off': refs['v1']['file'][:20]}
    if disk != 'absent':
        write(project / file, contents[disk])
    if op == MCP_CLEANUP_FAILS:
        write(project / MCP_CONFIGS[kind], 'not a config {')
        lock_file = project / 'apm.lock.yaml'
        lock_file.parent.mkdir(parents=True, exist_ok=True)
        with lock_file.open('ab') as f:
            f.write((b'' if lock != 'no entry' else b"lockfile_version: '1'\ndependencies: []\n")
                    + f'mcp_servers:\n- gone\nmcp_target_servers:\n  {TARGETS[kind]}:\n  - gone\n'.encode())
    args = ['install'] if op == MCP_CLEANUP_FAILS else op.split()
    args = args + (['./dep'] if named == 'TRUE' else []) + (['--force'] if force == 'TRUE' else [])
    r = apm(project, *args)
    data, lock_text = read(project / file), read(project / 'apm.lock.yaml') or b''
    h = recorded(lock_text, file)
    return args, r, (
        'declared' if b'./dep' in read(project / 'apm.yml') else 'undeclared',
        'absent' if data is None else next((n for n, c in contents.items() if c == data), 'other content'),
        next((v for v in ('v1', 'v2') if recorded(refs[v]['lock'], file) == h), 'other hash') if h
        else 'no path' if b'local_path: ./dep' in lock_text else 'no entry')


def exit_code_fits(row, end, r):
    op, lock = row[1], row[7]
    if op == MCP_CLEANUP_FAILS:
        return r.returncode == 1 and 'MCP cleanup failed' in r.stdout
    if op == 'install --frozen':
        return r.returncode == (0 if lock == 'no path' or end[1] == lock else 1)
    return r.returncode == 0


def check_conformance(out, work):
    log = tlc(out, 'conformance', 'Conformance', 'SPECIFICATION Spec\n' + constants('never', 'none', False))
    rows = {}
    for line in re.findall(r'ROW\|([^"\n]+)', log):
        fields = tuple(line.split('|'))
        rows[fields[:8]] = fields[8:]
    if len(rows) != 1920:
        return report(False, f'conformance: the model printed {len(rows)} runs, not 1920; read {out / "conformance.log"}')
    refs = {kind: references(work, kind) for kind in FILES}
    wrong = []
    with concurrent.futures.ThreadPoolExecutor(min(8, os.cpu_count() or 2)) as pool:
        futures = {pool.submit(drive, work, refs[row[0]], i, row): row for i, row in enumerate(rows)}
        for future in concurrent.futures.as_completed(futures):
            row = futures[future]
            args, r, got = future.result()
            if got != rows[row] or not exit_code_fits(row, rows[row], r):
                wrong.append(f'{FILES[row[0]]}: manifest {row[4]}, package {row[5]}, disk {row[6]}, lock {row[7]};'
                             f' apm-go {" ".join(args)} (rc {r.returncode}): model {rows[row]}, apm-go {got}')
    (out / 'conformance-differences.txt').write_text('\n'.join(sorted(wrong)), encoding='utf-8')
    report(not wrong, f'conformance: {len(rows)} runs of apm-go end where the model says' if not wrong else
           f'conformance: {len(wrong)} of {len(rows)} runs of apm-go do not end where the model says; all are in {out / "conformance-differences.txt"}\n      '
           + '\n      '.join(sorted(wrong)[:6]))


BUNDLE_FILES = {'verbatim': '.claude/agents/ag.md', 'converted': '.claude/commands/ag.md'}
BUNDLE_KEEP = '.claude/rules/bundle-keep.md'
SOURCES = {'verbatim': 'agents/ag.agent.md', 'converted': 'prompts/ag.prompt.md'}
LOCK_STATES = [(lock, 'none') for lock in ('v1', 'v2', 'no path', 'no entry')] + [
    (lock, bundled) for lock in ('no path', 'no entry') for bundled in ('b1', 'b2')]
SERVER_FILES = {'claude': '.mcp.json', 'codex': '.codex/config.toml'}
RULE = '---\ndescription: d\napplyTo: "**"\n---\nkeep\n'


def bundled_package(project, kind, content):
    write(project / 'dep/apm.yml', 'name: dep\nversion: 1.0.0\n')
    write(project / 'dep/.apm/instructions/keep.instructions.md', RULE)
    source = project / 'dep/.apm' / SOURCES[kind]
    source.unlink(missing_ok=True)
    if content != 'nothing':
        write(source, AGENT.format(content))


def run_or_exit(project, *args):
    r = apm(project, *args)
    if r.returncode:
        sys.exit(f'check: {" ".join(args)} failed for a reference:\n' + r.stdout + r.stderr)


def make_bundle(work, name, files):
    source = work / 'bundles' / name
    write(source / 'apm.yml', 'name: pub\nversion: 1.0.0\nlicense: MIT\ndependencies:\n  apm: []\n')
    write(source / '.apm/instructions/bundle-keep.instructions.md', RULE)
    for rel, content in files.items():
        write(source / rel, content)
    run_or_exit(source, 'pack')
    return source / 'build/pub-1.0.0'


def bundle_references(work, kind):
    bundles = {content: make_bundle(work, f'{kind}-{content}', {} if content == 'nothing' else
                                    {'.apm/' + SOURCES[kind].replace('.agent.md', '.md'): AGENT.format(content)}) for content in ('b1', 'b2', 'nothing')}
    locks, contents = {}, {'user': b'the user wrote this\n'}
    for lock, bundled in LOCK_STATES:
        project = work / f'bundle-reference-{kind}-{lock}-{bundled}'.replace(' ', '-')
        write(project / 'apm.yml', MANIFEST.format('claude'))
        bundled_package(project, kind, 'nothing' if lock.startswith('no') else lock)
        if lock != 'no entry':
            run_or_exit(project, 'install', './dep')
        if bundled != 'none':
            run_or_exit(project, 'install', str(bundles[bundled]))
        for name in (lock, bundled):
            if name not in ('none', 'no path', 'no entry'):
                contents[name] = read(project / BUNDLE_FILES[kind])
        locks[lock, bundled] = {rel: read(project / rel) for rel in ('apm.lock.yaml', 'apm.yml', KEEP, BUNDLE_KEEP)}
    contents['cut off'] = contents['v1'][:20]
    return bundles, locks, contents


def drive_bundle(work, refs, number, row):
    kind, op, manifest, content, ships, disk, lock, bundled = row
    bundles, locks, contents = refs
    project, file = work / f'bundle-row-{number}', BUNDLE_FILES[kind]
    bundled_package(project, kind, content)
    for rel, data in locks[lock, bundled].items():
        if data is not None:
            write(project / rel, data)
    write(project / 'apm.yml', locks['v1', 'none']['apm.yml'] if manifest == 'declared' else MANIFEST.format('claude'))
    if disk != 'absent':
        write(project / file, contents[disk])
    r = apm(project, *[str(bundles[ships]) if a == 'BUNDLE' else a for a in op.split()])
    data, lock_text = read(project / file), (read(project / 'apm.lock.yaml') or b'').decode()
    h = recorded(lock_text.encode(), file)
    rows = re.findall(r'^- kind: .*\n(?:  .*\n)*', lock_text, re.M)
    of_bundle = any(f'  value: {file}\n' in w and '  active_owner: local-bundle\n' in w for w in rows)
    owner = next((n for n, c in contents.items() if h == 'sha256:' + hashlib.sha256(c).hexdigest()), 'other hash') if h else None
    return r, ('declared' if b'./dep' in read(project / 'apm.yml') else 'undeclared',
               'absent' if data is None else next((n for n, c in contents.items() if c == data), 'other content'),
               owner if h and not of_bundle else 'no path' if 'local_path: ./dep' in lock_text else 'no entry',
               owner or 'other hash' if of_bundle else 'none')


def bundle_exit_fits(row, end, r):
    return r.returncode == (1 if row[1] == 'install --frozen' and end[1] != row[7] else 0)


def server_config(target, content):
    commands = {'user': 'mine', 'declared': 'declared', 'b1': 'b1', 'b2': 'b2'}
    if content == 'absent':
        return '{"mcpServers": {"own": {"command": "own"}}}' if target == 'claude' else '[mcp_servers.own]\ncommand = "own"\n'
    if target == 'claude':
        return '{"mcpServers": {"own": {"command": "own"}, "db": {"type": "stdio", "command": "%s", "args": []}}}' % commands[content]
    return f'[mcp_servers.own]\ncommand = "own"\n\n[mcp_servers.db]\ncommand = "{commands[content]}"\nargs = []\n\n[mcp_servers.db.env]\n'


def drive_server(work, bundles, number, target, row):
    op, declared, recorded_, ships, server = row
    project, config = work / f'server-row-{number}', SERVER_FILES[target]
    mcp = '  mcp:\n    - {name: db, registry: false, transport: stdio, command: declared}\n' if declared == 'TRUE' else ''
    write(project / 'apm.yml', MANIFEST.format(target) + mcp)
    if recorded_ == 'TRUE':
        write(project / 'apm.lock.yaml', "lockfile_version: '1'\ndependencies: []\nmcp_servers:\n- db\n"
              f'mcp_target_servers:\n  {target}:\n  - db\n')
    write(project / config, server_config(target, server))
    r = apm(project, *[str(bundles[ships]) if a == 'BUNDLE' else a for a in op.split()])
    text = (read(project / config) or b'').decode()
    found = re.search(r'"db": \{[^}]*?"command": "(\w+)"' if target == 'claude' else r'\[mcp_servers\.db\]\ncommand = "(\w+)"', text)
    if not re.search(r'"command": "own"' if target == 'claude' else r'command = "own"', text):
        return r, 'the server "own" is gone'
    return r, {'mine': 'user'}.get(found[1], found[1]) if found else 'absent'


def check_bundle_conformance(out, work):
    log = tlc(out, 'bundle-conformance', 'BundleConformance', 'SPECIFICATION Spec\n' + constants('never', 'none', True))
    rows = {f[:8]: f[8:] for f in (tuple(line.split('|')) for line in re.findall(r'ROW\|([^"\n]+)', log))}
    servers = {f[:5]: f[5] for f in (tuple(line.split('|')) for line in re.findall(r'SERVER\|([^"\n]+)', log))}
    if len(rows) != 2352 or len(servers) != 140:
        return report(False, f'bundle conformance: the model printed {len(rows)} runs and {len(servers)} runs with a server, '
                             f'not 2352 and 140; read {out / "bundle-conformance.log"}')
    refs = {kind: bundle_references(work, kind) for kind in BUNDLE_FILES}
    server_bundles = {name: make_bundle(work, f'server-{name}', {
        '.mcp.json': '{"mcpServers": {"db": {"type": "stdio", "command": "%s"%s}}}' % (
            name, ', "args": ["${input:x}"]' if name == 'refused' else '')}) for name in ('b1', 'b2', 'refused')}
    wrong = []
    with concurrent.futures.ThreadPoolExecutor(min(8, os.cpu_count() or 2)) as pool:
        futures = {pool.submit(drive_bundle, work, refs[row[0]], i, row): (row, end) for i, (row, end) in enumerate(rows.items())}
        futures |= {pool.submit(drive_server, work, server_bundles, f'{target}-{i}', target, row): ((target, *row), end)
                    for target in SERVER_FILES for i, (row, end) in enumerate(servers.items())}
        for future in concurrent.futures.as_completed(futures):
            row, end = futures[future]
            r, got = future.result()
            if got != end or not (bundle_exit_fits(row, end, r) if len(row) == 8 else r.returncode == 0):
                wrong.append(f'{" | ".join(row)} (rc {r.returncode}): model {end}, apm-go {got}')
    (out / 'bundle-conformance-differences.txt').write_text('\n'.join(sorted(wrong)), encoding='utf-8')
    total = len(rows) + 2 * len(servers)
    report(not wrong, f'bundle conformance: {total} runs of apm-go end where the model says' if not wrong else
           f'bundle conformance: {len(wrong)} of {total} runs of apm-go do not end where the model says; all are in '
           f'{out / "bundle-conformance-differences.txt"}\n      ' + '\n      '.join(sorted(wrong)[:6]))


def ordered_writes(project, items, args):
    if not sys.platform.startswith('linux'):
        apm(project, *args)
        return [((project / d / name) if (project / d / name).exists() else project / d).stat().st_mtime_ns for d, name in items]
    libc = ctypes.CDLL(None, use_errno=True)
    fd = libc.inotify_init1(os.O_NONBLOCK)
    watched = {libc.inotify_add_watch(fd, os.fsencode(project / d), 0x2 | 0x80 | 0x200): d for d in {d for d, _ in items}}
    try:
        apm(project, *args)
        data = os.read(fd, 1 << 20)
    finally:
        os.close(fd)
    last, at = {}, 0
    while at < len(data):
        watch, _, _, size = struct.unpack_from('iIII', data, at)
        last[(watched[watch], data[at + 16:at + 16 + size].rstrip(b'\0').decode())] = at
        at += 16 + size
    return [last.get(item, -1) for item in items]


def check_order(work):
    file, lock, manifest = ('.claude/agents', 'ag.md'), ('.', 'apm.lock.yaml'), ('.', 'apm.yml')
    other = MANIFEST.format('claude').replace('apm: []', 'apm:\n    - ./other')
    for number, (name, installed, edited, args, items) in enumerate((
            ('install writes the file, then the lock, then apm.yml', [], None, ['install', './dep'], [file, lock, manifest]),
            ('install removes an orphan file, then writes the lock', ['./dep', './other'], other, ['install'], [file, lock]),
            ('uninstall removes the file, writes the lock, writes apm.yml, then removes the module', ['./dep', './other'], None,
             ['uninstall', './dep'], [file, lock, manifest, ('apm_modules/_local', 'dep')]))):
        shown, reverse = set(), set()
        for attempt in range(10):
            p = work / f'order-{number}-{attempt}'
            write(p / 'apm.yml', MANIFEST.format('claude'))
            write(p / '.claude/agents/mine.md', 'mine\n')
            for dep, content in (('dep', 'v1'), ('other', 'nothing')):
                package(p, dep, content)
            for dep in installed:
                apm(p, 'install', dep)
            if edited:
                write(p / 'apm.yml', edited)
            times = ordered_writes(p, items, args)
            steps = list(enumerate(zip(times, times[1:])))
            shown |= {i for i, (first, second) in steps if first < second}
            reverse |= {i for i, (first, second) in steps if first > second}
            if reverse or len(shown) == len(steps):
                break
        report(not reverse and len(shown) == len(steps), f'order: {name}' + (
            ' -- the real order is another' if reverse else '' if len(shown) == len(steps) else ' -- the clock is too coarse to tell'))


parser = argparse.ArgumentParser(description='Check the deploy ownership model and that apm-go still behaves as it says.')
parser.add_argument('--binary', help='an apm-go binary to check instead of building this tree')
options = parser.parse_args()
out = ROOT / '.scratch' / 'verify-deploy-ownership' / datetime.datetime.now().strftime('%Y%m%d-%H%M%S')
work = out / 'work'
work.mkdir(parents=True)
for f in MODEL.glob('*.tla'):
    shutil.copy(f, out)
JAVA, JAR = java(), jar()
BINARY = pathlib.Path(options.binary).resolve() if options.binary else out / ('apm-go.exe' if WINDOWS else 'apm-go')
if not options.binary:
    subprocess.run(['go', 'build', '-o', str(BINARY), './cmd/apm-go'], cwd=ROOT, check=True)

with concurrent.futures.ThreadPoolExecutor(3) as pool:
    for ok, text in pool.map(lambda c: check_model(out, c), CHECKS):
        report(ok, text)
check_conformance(out, work)
check_bundle_conformance(out, work)
check_order(work)
print(f'output: {out}')
if failures:
    sys.exit(1)
shutil.rmtree(work)
