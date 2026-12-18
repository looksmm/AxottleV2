"""Fail closed if a page, asset or source screen is missing from this build."""
from pathlib import Path
import re
import sys

here = Path(__file__).resolve().parent
repo = here.parents[1]
app = repo / 'web/admin/app'
out = Path(sys.argv[1]) if len(sys.argv)>1 else repo / 'web/admin/out'
pages = {}
for line in (here/'screens.tsv').read_text().splitlines():
    if not line or line.startswith('#'):
        continue
    route, api, permissions, suite = line.split('|')
    if not all([route, api, permissions, suite]) or route in pages:
        sys.exit(f'Incomplete or duplicate screen {route}')
    if not any((here/f'test-{suite}.{ext}').is_file() for ext in ['cjs','py']):
        sys.exit(f'Missing suite {suite}')
    pages[route] = api
sources = {p.parent.relative_to(app).as_posix() if p.parent != app else 'index'
           for p in app.rglob('page.*') if p.suffix in ('.tsx','.jsx','.ts','.js')}
if sources != set(pages):
    sys.exit('Screen map mismatch '+repr(sources ^ set(pages)))
for name in pages:
    body = (out/(name+'.html')).read_text()
    for path in re.findall(r'(?:src|href)="/(_next/static/[^"?#]+)',body):
        if not (out/path).is_file():
            sys.exit('Missing asset '+path)
    if name.startswith('new/') and 'name="axottle-studio"' not in body:
        sys.exit('Missing source marker '+name)
for route in re.findall(r'"/new/[^"]+":\s*"/([^"?]+)', (repo/'internal/staticui/editor.go').read_text()):
    if route not in pages:
        sys.exit(f'Unknown bookmark destination {route}')
print(f'{len(pages)} source routes and their linked static assets checked')
