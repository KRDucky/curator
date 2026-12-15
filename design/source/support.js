/*
 * Local viewer for the Claude Design canvas files in this folder.
 *
 * Each *.dc.html loads ./support.js. On the design canvas the canvas serves its
 * own runtime; this file lets the same files open straight from disk (file://)
 * or any static server, so `open design/source/Pipeline.dc.html` shows the screen.
 *
 * It renders the <x-dc> template with the values from the file's
 * <script type="text/x-dc"> Component, the same way design/prototype.html does:
 * {{holes}} in text and attributes, <sc-for list as> and <sc-if value> blocks,
 * on* handlers bound to Component methods, and setState re-renders.
 *
 * Not part of the app. Keep it when syncing design/source from the canvas.
 */
(function () {
  'use strict';

  class DCLogic {
    constructor(props, rerender) { this.props = props || {}; this.state = {}; this._r = rerender; }
    setState(p) { this.state = Object.assign({}, this.state, typeof p === 'function' ? p(this.state) : p); this._r(); }
    forceUpdate() { this._r(); }
  }
  window.DCLogic = DCLogic;

  // Read the rest of the file as raw text before the HTML parser sees it:
  // <sc-for> inside <tbody> would otherwise be moved out of the table.
  document.write('<plaintext id="dc-src" style="display:none">');

  function lookup(path, scope) {
    path = path.trim();
    if (path === 'true') return true;
    if (path === 'false') return false;
    if (path === 'null') return null;
    if (/^-?\d+(\.\d+)?$/.test(path)) return Number(path);
    if (/^'.*'$|^".*"$/.test(path)) return path.slice(1, -1);
    let v = scope;
    for (const k of path.split('.')) { if (v == null) return undefined; v = v[k]; }
    return v;
  }
  const HOLE = /\{\{\s*([^}]+?)\s*\}\}/g;
  const single = (s) => { const m = /^\s*\{\{\s*([^}]+?)\s*\}\}\s*$/.exec(s || ''); return m ? m[1] : null; };
  const interp = (s, scope) => s.replace(HOLE, (_, p) => { const v = lookup(p, scope); return v == null ? '' : String(v); });
  const BOOL = { checked: 1, disabled: 1, selected: 1, hidden: 1, readonly: 1 };

  function parseAttrs(text) {
    const o = {}; const re = /([\w-]+)\s*=\s*"([^"]*)"/g; let m;
    while ((m = re.exec(text))) o[m[1]] = m[2];
    return o;
  }

  function renderChildren(nodes, scope, out) {
    for (let i = 0; i < nodes.length; i++) {
      const n = nodes[i];
      if (n.nodeType === 8) {
        const t = n.data.trim();
        const isFor = t.startsWith('SCFOR '), isIf = t.startsWith('SCIF ');
        if (!isFor && !isIf) continue;
        const open = isFor ? 'SCFOR ' : 'SCIF ', close = isFor ? '/SCFOR' : '/SCIF';
        let depth = 1, j = i + 1; const inner = [];
        for (; j < nodes.length; j++) {
          const c = nodes[j];
          if (c.nodeType === 8) {
            const ct = c.data.trim();
            if (ct.startsWith(open)) depth++;
            else if (ct === close && --depth === 0) break;
          }
          inner.push(c);
        }
        const a = parseAttrs(t);
        if (isFor) {
          const list = lookup(single(a.list) || '', scope) || [];
          const as = a.as || 'item';
          list.forEach((item, idx) => {
            const s2 = Object.create(scope); s2[as] = item; s2.$index = idx;
            renderChildren(inner, s2, out);
          });
        } else if (lookup(single(a.value) || 'false', scope)) {
          renderChildren(inner, scope, out);
        }
        i = j;
        continue;
      }
      const r = renderNode(n, scope);
      if (r) out.push(r);
    }
    return out;
  }

  function renderNode(n, scope) {
    if (n.nodeType === 3) return document.createTextNode(n.data.indexOf('{{') >= 0 ? interp(n.data, scope) : n.data);
    if (n.nodeType !== 1) return null;
    const el = n.cloneNode(false);
    for (const at of Array.from(n.attributes)) {
      const name = at.name, val = at.value;
      if (name.startsWith('hint-')) { el.removeAttribute(name); continue; }
      if (/^on[a-z]+$/.test(name)) {
        el.removeAttribute(name);
        const fn = lookup(single(val) || '', scope);
        if (typeof fn === 'function') el.addEventListener(name.slice(2), (e) => { e.preventDefault(); fn(e); });
        continue;
      }
      if (val.indexOf('{{') < 0) continue;
      const p = single(val);
      if (p && BOOL[name]) {
        const v = lookup(p, scope);
        if (v) el.setAttribute(name, ''); else el.removeAttribute(name);
        if (name === 'checked') el.checked = !!v;
        continue;
      }
      el.setAttribute(name, p ? (lookup(p, scope) ?? '') : interp(val, scope));
    }
    if (n.tagName === 'TEXTAREA') { el.textContent = interp(n.textContent, scope); return el; }
    const src = n.tagName === 'TEMPLATE' ? n.content.childNodes : n.childNodes;
    for (const c of renderChildren(Array.from(src), scope, [])) el.appendChild(c);
    if (n.tagName === 'INPUT' && n.hasAttribute('value')) el.value = el.getAttribute('value');
    return el;
  }

  function start() {
    const holder = document.getElementById('dc-src');
    if (!holder) return;
    const raw = holder.textContent;
    holder.remove();

    const body = (/<x-dc>([\s\S]*?)<\/x-dc>/.exec(raw) || [, ''])[1];
    const helmet = (/<helmet>([\s\S]*?)<\/helmet>/.exec(body) || [, ''])[1];
    const markup = body.replace(/<helmet>[\s\S]*?<\/helmet>/, '')
      .replace(/<sc-for\b([^>]*)>/g, '<!--SCFOR $1-->').replace(/<\/sc-for>/g, '<!--/SCFOR-->')
      .replace(/<sc-if\b([^>]*)>/g, '<!--SCIF $1-->').replace(/<\/sc-if>/g, '<!--/SCIF-->');

    const head = document.createElement('template');
    head.innerHTML = helmet;
    document.head.appendChild(head.content);

    const sm = /<script type="text\/x-dc"([^>]*)>([\s\S]*?)<\/script>/.exec(raw);
    let Component = DCLogic, props = {};
    if (sm) {
      const pm = /data-props='([^']*)'/.exec(sm[1]);
      if (pm) {
        try {
          for (const [k, v] of Object.entries(JSON.parse(pm[1]))) {
            if (!k.startsWith('$') && v && 'default' in v) props[k] = v.default;
          }
        } catch (e) { console.error('support.js: bad data-props', e); }
      }
      try { Component = new Function('DCLogic', sm[2] + '\nreturn Component;')(DCLogic); }
      catch (e) { console.error('support.js: component script failed', e); }
    }

    const tpl = document.createElement('template');
    tpl.innerHTML = markup;
    const nodes = Array.from(tpl.content.childNodes);
    const root = document.createElement('div');
    root.id = 'dc-root';
    document.body.appendChild(root);

    let inst;
    const draw = () => {
      let vals = {};
      try { vals = inst.renderVals() || {}; } catch (e) { console.error('support.js: renderVals failed', e); }
      const frag = document.createDocumentFragment();
      for (const n of renderChildren(nodes, vals, [])) frag.appendChild(n);
      root.replaceChildren(frag);
    };
    inst = new Component(props, draw);
    draw();

    root.addEventListener('click', (e) => {
      const a = e.target.closest('a');
      if (a && (a.getAttribute('href') || '#') === '#') e.preventDefault();
    });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();
