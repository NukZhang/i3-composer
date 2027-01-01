"""归档经确认的静态原型，生成可复核的清单。原始文件不参与应用打包。"""
from pathlib import Path
import hashlib
import json
import shutil
import re
from html.parser import HTMLParser


def archive(source, out, spec):
    base = out/'docs/prototype'
    original = base/'original'
    source = source.resolve()
    if source in out.resolve().parents or not (source/'index.html').is_file():
        raise ValueError('原型须为独立的静态目录，包含 index.html')
    files = {}
    allowed = {'.html','.css','.js','.png','.jpg','.jpeg','.svg','.woff','.woff2','.ttf','.webp','.gif','.ico'}
    for f in sorted(source.rglob('*')):
        if f.is_symlink():
            raise ValueError('原型不接受符号链接')
        if not f.is_file() or f.suffix.lower() not in allowed:
            continue
        rel = f.relative_to(source)
        if any(part.startswith('.') for part in rel.parts):
            continue
        target = original/rel
        target.parent.mkdir(parents=True,exist_ok=True)
        shutil.copyfile(f,target)
        files[rel.as_posix()] = hashlib.sha256(target.read_bytes()).hexdigest()
    manifest = dict(story=spec['story'],files=files,entry='index.html',
                    viewports=[[1360,820],[390,844]], maxDiffRatio=0.005)
    (base/'manifest.json').write_text(json.dumps(manifest,indent=2,ensure_ascii=False)+'\n')
    module = spec['entity'].lower()
    mapping = dict(page=f"frontend/src/modules/{module}/views/{spec['entity']}List.vue",
                   endpoint='/api/'+spec['slug'],fields={n:t for n,t,_ in spec['fields']},
                   selectors={'search':'.tools input','table':'tbody','pager':'footer','detail':'tbody .link'})
    (base/'mapping.json').write_text(json.dumps(mapping,indent=2,ensure_ascii=False)+'\n')
    write_semantics(base, out, files)


def _page(key):
    return dict(pageId=key, title='', route='', filters=[], columns=[],
                drawerDepth=0, drawers=[], metricFields=[])


class SemanticParser(HTMLParser):
    def __init__(self, path):
        super().__init__()
        self.default = _page(path.stem)
        self.spec = dict(schemaVersion=1, sourceFile=path.name, zeroCdnPassed=True,
                         externalLinks=[], themes=dict(light={}, dark={}), pages=[])
        self.stack = []

    def handle_starttag(self, tag, attrs):
        a = {k:(v or '').strip() for k,v in attrs}
        classes = set(a.get('class','').split())
        page,depth,nav,filters = self.stack[-1][1:5] if self.stack else (self.default,0,False,False)
        nav = nav or tag=='nav' or 'sidebar' in classes
        filters = filters or bool(classes & {'tools','filters','filter-bar'})
        if tag in ('link','script'):
            link = a.get('href' if tag=='link' else 'src','')
            if re.match(r'^(https?:)?//',link,re.I):
                self.spec['externalLinks'].append(link)
                self.spec['zeroCdnPassed'] = False
        route = a.get('data-route') or (a.get('href','') if nav and tag=='a' else '')
        key = a.get('data-page') or route
        if key:
            pages = self.spec['pages']
            page = next((p for p in pages if p['pageId']==key or route and p['route']==route),None)
            if page is None:
                page = _page(key)
                pages.append(page)
            depth = 0
            page['pageId'] = a.get('data-page') or page['pageId']
            page['route'] = route or page['route']
            page['title'] = a.get('data-title') or a.get('title') or page['title']
        if tag in ('input','select','textarea') or a.get('data-filter') or filters and a.get('data-field'):
            field = a.get('data-filter') or a.get('name') or a.get('data-field') or a.get('id') or a.get('placeholder')
            if field and field not in page['filters']:
                page['filters'].append(field)
        if 'data-drawer' in a or classes & {'drawer','drawer-stack'}:
            depth += 1
            page['drawerDepth'] = max(page['drawerDepth'],depth)
            page['drawers'].append(dict(id=a.get('data-drawer') or a.get('id',''),depth=depth))
        metric = a.get('data-metric') or a.get('data-metric-key')
        if not metric and ('data-complete' in a or classes & {'metric','metric-card'}):
            metric = a.get('data-field') or a.get('data-key') or a.get('id')
        item = None
        if metric:
            item = dict(key=metric,label=a.get('data-label') or a.get('aria-label'),unit=a.get('data-unit',''),requireDataComplete=True)
            page['metricFields'].append(item)
        self.stack.append((tag,page,depth,nav,filters,key,item,[]))
        if tag in 'area base br col embed hr img input link meta param source track wbr'.split():
            self.handle_endtag(tag)

    def handle_data(self, data):
        for frame in self.stack:
            frame[-1].append(data)

    def handle_endtag(self, tag):
        if not any(frame[0]==tag for frame in self.stack):
            return
        while self.stack:
            name,page,_,nav,_,key,item,parts = self.stack.pop()
            text = ' '.join(' '.join(parts).split())
            if name=='style':
                _tokens(text,self.spec['themes'])
            if name=='th':
                page['columns'].append(text)
            if (name in ('h1','h2','title') or key and nav) and not page['title']:
                page['title'] = text
            if item and not item['label']:
                item['label'] = text or item['key']
            if name==tag:
                break


def _tokens(css, themes):
    for selector,body in re.findall(r'([^{}]+)\{([^{}]*)\}',css):
        selector = re.sub(r"""['"\s]""",'',selector)
        if '[data-theme=dark]' in selector or '.theme-dark' in selector:
            theme = 'dark'
        elif ':root' in selector or '[data-theme=light]' in selector:
            theme = 'light'
        else:
            continue
        for k,v in re.findall(r'(--[\w-]+)\s*:\s*([^;}]+)',body):
            themes[theme][k] = v.strip()


def extract_semantic_spec(html_path):
    path = Path(html_path)
    parser = SemanticParser(path)
    parser.feed(path.read_text(encoding='utf8'))
    parser.close()
    while parser.stack:
        parser.handle_endtag(parser.stack[-1][0])
    if not parser.spec['pages'] or any(parser.default[k] for k in ('columns','filters','metricFields','drawers')):
        parser.spec['pages'].append(parser.default)
    return parser.spec


def write_semantics(base, out, files):
    original = base/'original'
    result = extract_semantic_spec(original/'index.html')
    for file in files:
        if file.lower().endswith('.css'):
            _tokens((original/file).read_text(encoding='utf8'),result['themes'])
        if file=='index.html' or not file.lower().endswith('.html'):
            continue
        other = extract_semantic_spec(original/file)
        result['pages'].extend(other['pages'])
        result['externalLinks'].extend(other['externalLinks'])
        for mode,tokens in other['themes'].items():
            result['themes'][mode].update(tokens)
    result['zeroCdnPassed'] = not result['externalLinks']
    (base/'semantic-spec.json').write_text(json.dumps(result,indent=2,ensure_ascii=False)+'\n')
    # 仅注入颜色、尺寸等静态值，不把原型 CSS 中的 URL 或可执行内容带进工程。
    with (out/'frontend/src/styles/theme-tokens.css').open('a') as css:
        for mode,tokens in result['themes'].items():
            selector = ':root,' if mode=='light' else ''
            css.write(f'{selector}[data-theme="{mode}"] {{\n')
            for key,value in tokens.items():
                if re.fullmatch(r'[\w#.,% ()-]+',value) and not re.search(r'(url|expression)\s*\(',value,re.I):
                    css.write(f'  {key}: {value};\n')
            css.write('}\n')
    units = {field['key']:field['unit'] for page in result['pages'] for field in page['metricFields']}
    (out/'frontend/src/shared/metrics.ts').write_text(
        'export const metricUnits: Record<string, string> = '+json.dumps(units,ensure_ascii=False)+'\n')
