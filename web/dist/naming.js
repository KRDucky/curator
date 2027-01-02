'use strict';

// All supported formats, sample output and revisions come from the engine.
async function namingPage() {
  openPanel('Naming');
  const tabs = element('div', null, 'bar');
  tabs.setAttribute('role', 'group');
  tabs.setAttribute('aria-label', 'Library');
  const editor = element('div', null, 'stack');
  $('content').append(tabs, editor);
  let version = 0,
    dirty = false,
    busy = false;
  askBeforeLeaving(() => dirty && 'Discard unsaved naming changes?');
  async function edit(lib) {
    if (busy || (dirty && !confirm('Discard unsaved naming changes?'))) return;
    busy = true;
    for (const tab of tabs.children) tab.disabled = true;
    const endpoint = 'naming?library=' + encodeURIComponent(lib);
    const loading = element('p', 'Loading formats…');
    loading.setAttribute('role', 'status');
    tabs.after(loading);
    editor.inert = true;
    let schema;
    try {
      schema = await api(endpoint);
    } catch (e) {
      if (editor.isConnected) $('notice').textContent = 'Could not load formats. ' + e.message;
      return;
    } finally {
      loading.remove();
      editor.inert = false;
      for (const tab of tabs.children) tab.disabled = false;
      busy = false;
    }
    if (!editor.isConnected) return;
    dirty = false;
    const page = ++version;
    for (const button of tabs.children) button.setAttribute('aria-pressed', String(button.value === lib));
    editor.replaceChildren();
    const controls = new Map();
    const feedback = new Map();
    function clearErrors() {
      for (const [key, message] of feedback) {
        message.textContent = '';
        controls.get(key).removeAttribute('aria-invalid');
      }
    }
    const output = element('section', null, 'stack');
    output.setAttribute('aria-live', 'polite');
    const impact = element('section');
    const presets = element('div', null, 'bar');
    const actions = element('div', null, 'bar');
    const filter = field('Find a token', 'search');
    const tokens = element('div', null, 'results');
    let active,
      revision = 0,
      delay,
      valid = false;
    function values() {
      return Object.fromEntries(Array.from(controls, ([id, input]) => [id, input.value]));
    }
    function lock(on) {
      busy = on;
      for (const input of controls.values()) input.disabled = on;
      for (const node of [actions, presets, tokens, tabs]) for (const b of node.children) b.disabled = on;
      filter.input.disabled = on;
    }
    async function send(op, approval) {
      const request = ++revision;
      const formats = values();
      if (op !== 'preview') lock(true);
      try {
        const body =
          op === 'undo' ? { action: op, id: approval } : { action: op, formats, revision: approval };
        if (op === 'rename') body.titles = 'all';
        const data = await api(endpoint, body);
        if (page !== version || request !== revision || !editor.isConnected) return;
        output.replaceChildren();
        impact.replaceChildren();
        clearErrors();
        const errors = Object.entries(data.errors || {});
        valid = errors.length === 0;
        for (const [key, value] of errors) {
          const text = [value].flat().filter(Boolean).join(' · ') || 'Invalid naming format.';
          if (feedback.has(key)) {
            controls.get(key).setAttribute('aria-invalid', 'true');
            feedback.get(key).textContent = text;
          } else output.append(element('p', text, 'bad'));
        }
        for (const path of data.preview || []) output.append(element('code', path));
        if (!valid) return;
        if (op === 'save') {
          dirty = false;
          $('notice').textContent = 'Naming formats saved.';
        }
        if (['impact', 'rename', 'undo'].includes(op)) await watch(data.id, op, request);
      } catch (e) {
        if (page === version && request === revision) {
          valid = false;
          output.textContent = e.message;
          impact.replaceChildren();
        }
      } finally {
        if (op !== 'preview' && page === version && request === revision) lock(false);
      }
    }
    async function watch(id, op, request, offset = 0, expected = null, skipped = 0) {
      const current = () => editor.isConnected && page === version && request === revision;
      if (!current()) return;
      const job = await api(endpoint + '&' + new URLSearchParams({ id, offset }));
      if (!current()) return;
      if (offset && expected !== job.revision) {
        impact.replaceChildren(element('p', 'Files changed. Start a fresh preview.'));
        return;
      }
      const state = element('p', [job.state, job.message].filter(Boolean).join(' · '));
      if (!offset) impact.replaceChildren(state);
      if (['pending', 'queued', 'scanning', 'renaming', 'running'].includes(job.state)) {
        await new Promise((resolve) => setTimeout(resolve, 1500));
        if (current()) await watch(id, op, request);
        return;
      }
      const rows = job.rows || [];
      for (const row of rows) {
        const line = element('div', null, 'line');
        line.append(element('code', row.from), element('code', row.to));
        if (row.problem) {
          skipped++;
          line.append(element('p', row.problem, 'bad'));
        }
        impact.append(line);
      }
      const count = offset + rows.length;
      if (job.more && rows.length) {
        const more = action('Load more', async () => {
          await watch(id, op, request, count, job.revision, skipped);
          more.remove();
        });
        impact.append(more);
      } else if (op === 'impact' && job.state === 'ready' && job.revision && count && !job.more) {
        const eligible = count - skipped;
        const summary = eligible + ' ready to rename · ' + skipped + ' skipped';
        impact.append(element('p', summary));
        if (!eligible) return;
        impact.append(
          action('Rename files', async () => {
            if (
              !current() ||
              busy ||
              !confirm(
                summary + '. Apply these changes in ' + libraries[lib] + '? This changes files on disk.'
              )
            )
              return;
            await send('rename', job.revision);
          })
        );
      } else if (op === 'rename' && job.state === 'done') {
        impact.append(
          action('Undo rename', async () => {
            if (current() && !busy && confirm('Undo this rename job?')) await send('undo', id);
          })
        );
      }
    }
    function changed() {
      clearErrors();
      dirty = true;
      valid = false;
      revision++;
      impact.replaceChildren();
      output.textContent = 'Checking…';
      clearTimeout(delay);
      delay = setTimeout(() => {
        if (page === version && editor.isConnected) send('preview');
      }, 300);
    }
    for (const preset of schema.presets || [])
      presets.append(
        action(preset.name, () => {
          for (const [id, value] of Object.entries(preset.formats))
            if (controls.has(id)) controls.get(id).value = value;
          changed();
        })
      );
    editor.append(presets);
    for (const spec of schema.fields) {
      const f = field(spec.label, 'text');
      f.label.className = 'whole'; // formats are long
      f.input.value = spec.value;
      f.input.onfocus = () => {
        active = f.input;
      };
      f.input.oninput = changed;
      active ||= f.input;
      controls.set(spec.id, f.input);
      const message = element('small', '', 'bad');
      message.id = 'naming-error-' + controls.size;
      message.setAttribute('role', 'status');
      feedback.set(spec.id, message);
      f.input.setAttribute('aria-describedby', message.id);
      editor.append(f.label, message);
    }
    function reference() {
      tokens.replaceChildren();
      for (const item of schema.tokens) {
        if (!(item.token + ' ' + item.description).toLowerCase().includes(filter.input.value.toLowerCase()))
          continue;
        const b = action(item.token, () => {
          active.setRangeText(item.token, active.selectionStart, active.selectionEnd, 'end');
          active.focus();
          changed();
        });
        b.append(element('small', item.description));
        tokens.append(b);
      }
      if (!tokens.children.length) tokens.textContent = 'No matching tokens.';
    }
    filter.input.oninput = reference;
    reference();
    function validated(op) {
      if (!valid) throw new Error('Wait for a valid preview.');
      return send(op);
    }
    actions.append(
      action('Save formats', () => validated('save')),
      action('Preview existing files', () => validated('impact'))
    );
    editor.append(element('h3', 'Preview'), output, actions, impact, filter.label, tokens);
    await send('preview');
  }
  for (const [id, name] of Object.entries(libraries))
    if (id) {
      const button = action(name, () => edit(id));
      button.value = id;
      tabs.append(button);
    }
  await edit(library || 'tv');
}
