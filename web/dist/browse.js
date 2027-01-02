'use strict';

// Only attach this to local container paths. A client or source path may
// describe a different machine, even when the two paths look identical.
function localPath(field, files = false) {
  const wrapper = element('div', null, 'path-control');
  wrapper.append(
    field.label,
    action('Browse', () => browsePath(field.input, files))
  );
  return { ...field, label: wrapper };
}

function browsePath(target, files) {
  const modal = element('dialog', null, 'picker');
  const heading = element('h2', files ? 'Choose a file' : 'Choose a folder');
  modal.setAttribute('aria-label', heading.textContent);
  const entry = field('Open container path', 'text', '/data');
  const filter = field('Filter this folder', 'search');
  const crumbs = element('div', null, 'bar');
  const rows = element('div', null, 'picker-list');
  const pages = element('div', null, 'bar');
  const status = element('p');
  status.setAttribute('role', 'status');
  let current = '',
    revision = 0,
    debounce;
  function choose(path) {
    target.value = path;
    for (const type of ['input', 'change']) target.dispatchEvent(new Event(type, { bubbles: true }));
    modal.close();
  }
  const select = action('Use this folder', () => choose(current));
  select.hidden = files;
  function go(path) {
    filter.input.value = '';
    return show(path);
  }
  async function openEntry() {
    const path = entry.input.value;
    const slash = path.lastIndexOf('/');
    if (files && slash > 0 && slash < path.length - 1) {
      const token = ++revision;
      clearTimeout(debounce);
      const name = path.slice(slash + 1);
      status.textContent = 'Checking path…';
      try {
        const matches = await api('browse', { path: path.slice(0, slash), filter: name, files: true });
        if (!modal.open || revision !== token) return;
        if (matches.Entries.some((item) => !item.Folder && item.Name === name)) return choose(path);
      } catch {
        // The parent of an allowed mount is usually outside the allowlist.
        if (!modal.open || revision !== token) return;
      }
    }
    return go(path);
  }
  async function show(path, offset = 0) {
    clearTimeout(debounce);
    const request = ++revision;
    entry.input.value = current = path;
    status.textContent = 'Reading folders…';
    rows.replaceChildren();
    pages.replaceChildren();
    crumbs.replaceChildren(action('Mounts', () => go('')));
    select.disabled = true;
    if (document.activeElement !== filter.input) filter.input.disabled = true;
    try {
      const page = await api('browse', { path, filter: filter.input.value, offset, files });
      if (request !== revision || !modal.open) return;
      if (!path) {
        for (const root of page.Roots) rows.append(action(root, () => go(root)));
        status.textContent = page.Roots.length
          ? 'Paths inside the Curator container'
          : 'No mounts configured. Set CURATOR_BROWSE_ROOTS.';
        return;
      }
      let part = page.Root;
      const crumb = (p) => action(p === page.Root ? p : p.split('/').pop(), () => go(p));
      crumbs.append(crumb(part));
      for (const name of path.slice(part.length).split('/').filter(Boolean)) {
        part += '/' + name;
        crumbs.append(crumb(part));
      }
      if (path !== page.Root)
        pages.append(action('Parent folder', () => go(path.slice(0, path.lastIndexOf('/')))));
      select.disabled = filter.input.disabled = false;
      for (const item of page.Entries) {
        const next = path + '/' + item.Name;
        rows.append(
          action(item.Name + (item.Folder ? '/' : ''), () => (item.Folder ? go(next) : choose(next)))
        );
      }
      if (offset) pages.append(action('Previous', () => show(path, Math.max(0, offset - 80))));
      if (page.More) pages.append(action('Next', () => show(path, offset + page.Entries.length)));
      pages.append(
        element(
          'small',
          (page.Writable ? 'Writable' : 'Read only') +
            ' · Device ' +
            page.Device +
            (page.MountID ? ' · Mount ' + page.MountID : '')
        )
      );
      status.textContent = rows.childElementCount
        ? 'Showing ' + (offset + 1) + '–' + (offset + rows.childElementCount)
        : filter.input.value
          ? 'No matches.'
          : files
            ? 'No files or folders here.'
            : 'No subfolders here.';
      if (page.Truncated)
        status.textContent += ' · Limited to 10,000 matches. Filter by name to narrow this list.';
    } catch (e) {
      if (request !== revision) return;
      status.textContent = e.message;
      filter.input.disabled = !path;
      rows.append(action('Retry', () => show(path, offset)));
    }
  }
  entry.input.oninput = () => {
    clearTimeout(debounce);
    revision++;
    select.disabled = true;
    filter.input.disabled = true;
    rows.replaceChildren();
    pages.replaceChildren();
    status.textContent = 'Open the path to check it.';
  };
  entry.input.onkeydown = (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      openEntry();
    }
  };
  filter.input.oninput = () => {
    revision++;
    clearTimeout(debounce);
    debounce = setTimeout(() => show(current), 180);
  };
  rows.onkeydown = (e) => {
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
    e.preventDefault();
    const destination = {
      ArrowDown: e.target.nextElementSibling,
      ArrowUp: e.target.previousElementSibling,
      Home: rows.firstChild,
      End: rows.lastChild
    }[e.key];
    destination?.focus();
  };
  const top = element('div', null, 'bar');
  top.append(
    heading,
    action('Cancel', () => modal.close())
  );
  const pathBar = element('div', null, 'path-control');
  pathBar.append(entry.label, action('Open', openEntry));
  modal.append(top, pathBar, crumbs, filter.label, status, rows, pages, select);
  document.body.append(modal);
  modal.onclose = () => {
    clearTimeout(debounce);
    modal.remove();
    target.focus();
  };
  modal.showModal();
  go(files ? target.value.slice(0, Math.max(0, target.value.lastIndexOf('/'))) : target.value);
}
