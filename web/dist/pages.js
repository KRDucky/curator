'use strict';

// Every area is a page beside the rail with its own address, so Back, Forward,
// Reload and a copied link all work. The library stays underneath as it was
// left. Dialogs are only for picking a file or folder.

const pane = document.getElementById('page');
let page = null; // the title whose page is open
let place = ''; // the address of what is open
let home = ''; // the library an empty address opens
let from = null; // what had the focus in the library

// Address, name, what opens it, and what this server needs for it.
const pages = {
  calendar: ['Calendar', () => calendarPage()],
  'activity/queue': ['Queue', () => queuePage()],
  'import/unmatched': ['Unmatched files', () => unmatchedPage()],
  'import/manual': ['Manual import', () => manualImport(), 'manual-import'],
  'import/staging': ['Staging library', () => stagingPage()],
  'library/add': ['Add title', () => addTitlePage()],
  'library/edit': ['Edit titles', () => editPage(shown)],
  settings: ['Settings', () => settingsHome()],
  'settings/general': ['General', () => preferencesPage('General')],
  'settings/users-security': ['Users & security', () => preferencesPage('Users & security')],
  'settings/remote-access': ['Remote access', () => preferencesPage('Remote access')],
  'settings/api-access': ['API access', () => apiAccess()],
  'settings/root-folders': ['Root folders', () => rootFoldersPage()],
  'settings/files-folders': ['Files & folders', () => preferencesPage('Files & folders')],
  'settings/naming': ['Naming', () => namingPage(), 'naming'],
  'settings/metadata-providers': ['Metadata providers', () => preferencesPage('Metadata providers')],
  'settings/provider-keys': ['Provider keys', () => providerKeysPage()],
  'settings/quality-profiles': ['Quality profiles', () => profilesPage()],
  'settings/custom-formats': ['Custom formats & guides', () => preferencesPage('Custom formats & guides')],
  'settings/indexers': ['Indexers', () => indexersPage()],
  'settings/download-clients': ['Download clients', () => clientsPage()],
  'settings/connections': ['Connections & notifications', () => connectionsPage()],
  'settings/migrate': ['Migrate', () => migratePage()],
  'settings/migration-checks': ['Migration checks', () => migrationChecksPage()]
};
// The sections of Settings. A name without an address is still to come.
const settingsAreas = [
  ['Curator', ['settings/general', 'settings/users-security', 'settings/remote-access', 'settings/api-access']],
  ['Library', ['settings/root-folders', 'settings/files-folders', 'settings/naming', 'Categories & tags', 'settings/metadata-providers', 'settings/provider-keys']],
  ['Releases', ['settings/quality-profiles', 'settings/custom-formats', 'settings/indexers', 'settings/download-clients']],
  ['Automation', ['Import lists', 'External processing', 'settings/connections']],
  ['Moving to Curator', ['settings/migrate', 'settings/migration-checks']]
];
const offered = (address) => Object.hasOwn(pages, address) && (!pages[address][2] || !!features[pages[address][2]]);
const libraryAddress = (key = library) => 'library' + (key ? '/' + key.replace('_', '-') : '');
/** The library an address names, or undefined when it names something else. */
function libraryOf(address) {
  if (!address) return home;
  return Object.keys(libraries).find((key) => libraryAddress(key) === address);
}

// What the open page still has to stop, and the question to ask before its
// work is thrown away.
let leaving = [], unsaved = null;
function onLeave(fn) { leaving.push(fn); }
function askBeforeLeaving(question) { unsaved = question; }
function mayLeave() {
  const question = unsaved?.();
  return !question || confirm(question);
}

/** Put an empty page in place. Its address joins the history unless it is there already. */
function enter(name, address, { parent = null, kind = '', state = null } = {}) {
  if (pane.hidden) from = document.activeElement;
  clearPage();
  if (address !== place) history.pushState(state, '', '#' + address);
  else if (state) history.replaceState(state, '', '#' + address);
  place = address;
  pane.className = ('page ' + kind).trim();
  pane.hidden = false;
  pane.scrollTop = 0;
  $('library').inert = true;
  $('detailName').textContent = name;
  const up = $('close');
  up.hidden = !parent;
  if (parent) {
    up.textContent = parent.name;
    up.onclick = () => go(parent.address);
  }
  drawSections();
  markMenu();
  $('detailName').focus({ preventScroll: true });
}
function clearPage() {
  page = null;
  unsaved = null;
  for (const stop of leaving.splice(0)) stop();
  $('notice').textContent = '';
  $('content').replaceChildren();
}

/**
 * Open the page of an area. Its name gives the address. The pages of a title
 * pass theirs, with the title they lead back to.
 */
function openPanel(name, options = {}) {
  const address = options.address || Object.keys(pages).find((a) => pages[a][0] === name);
  const inSettings = address.startsWith('settings/');
  light('');
  enter(name, address, {
    parent: inSettings ? { name: 'Settings', address: 'settings' }
      : address.startsWith('library/') ? { name: 'Library', address: libraryAddress() } : null,
    kind: inSettings ? 'inSettings form' : ['library/add', 'library/edit', 'import/manual'].includes(address) ? 'form' : '',
    ...options
  });
}
const titleAddress = (title) => 'title/' + title.ID;
function openPage(t) {
  enter(t.Name, titleAddress(t), { parent: { name: 'Library', address: libraryAddress() }, kind: 'ofTitle' });
  page = t;
}

/** Show the library, whatever is open. */
function toLibrary(key = library) {
  const open = !pane.hidden;
  const address = libraryAddress(key);
  if (open) {
    clearPage();
    pane.hidden = true;
    $('library').inert = false;
    light('');
  }
  if (address !== place && !(place === '' && key === home)) history.pushState(null, '', '#' + address);
  place = address;
  if (key !== library) {
    library = key;
    offset = 0;
    load();
  } else markMenu();
  if (open && from?.isConnected) from.focus({ preventScroll: true });
}

/** Follow an address from a menu or a link. */
function go(address) {
  if (mayLeave()) openAt(address);
}
function openAt(address) {
  const title = /^title\/([0-9a-f-]{36})(?:\/(releases|import))?$/.exec(address);
  if (title && !title[2]) return detail({ ID: title[1], Name: '' });
  if (title) return openForTitle(title[1], title[2]);
  if (!offered(address) || (address === 'library/edit' && !shown.length)) return toLibrary(libraryOf(address));
  const notice = $('notice');
  Promise.resolve(pages[address][1]()).catch((e) => { if (place === address) notice.textContent = e.message; });
}
/** A page under a title only knows its ID when it is opened by address. */
async function openForTitle(id, what) {
  const options = history.state?.search || {};
  const address = 'title/' + id + '/' + what;
  openPanel('', { address, parent: { name: 'Title', address: 'title/' + id } });
  const content = $('content'), waiting = element('p', 'Loading…');
  content.append(waiting);
  try {
    const { title } = await api('titles/' + id);
    if (!waiting.isConnected) return;
    if (what === 'releases') releaseSearch(title, options);
    else if (offered('import/manual')) await manualImport(title);
    else openAt('title/' + id);
  } catch (e) { if (waiting.isConnected) waiting.replaceWith(element('p', e.message, 'bad')); }
}

/** Open what the address bar says: on load, and with Back and Forward. */
function openAddress() {
  const address = location.hash.slice(1);
  if (address === place && !pane.hidden) return;
  if (!mayLeave()) {
    history.pushState(null, '', '#' + place);
    return;
  }
  place = address;
  const known = offered(address) || address.startsWith('title/') || libraryOf(address) !== undefined;
  if (!known) history.replaceState(null, '', '#' + (place = libraryAddress()));
  openAt(known ? address : place);
}
addEventListener('popstate', () => { if (!$('library').hidden) openAddress(); });

/** The rail shows where you are. A title keeps its library lit. */
function markMenu() {
  const inLibrary = pane.hidden || /^(library|title)\//.test(place);
  for (const tab of $('tabs').children) tab.setAttribute('aria-current', inLibrary && tab.dataset.library === library ? 'page' : 'false');
  for (const button of document.querySelectorAll('#rail [data-go]')) {
    const to = button.dataset.go;
    button.setAttribute('aria-current', place === to || place.startsWith(to + '/') ? 'page' : 'false');
  }
  document.title = (pane.hidden ? libraries[library] : $('detailName').textContent || 'Library') + ' · Curator';
}
/** Every page of Settings lists the others beside it. */
function drawSections() {
  const nav = $('sections');
  nav.hidden = !place.startsWith('settings/');
  nav.replaceChildren();
  if (nav.hidden) return;
  for (const [name, items] of settingsAreas) {
    const group = element('div');
    group.append(element('b', name));
    for (const address of items.filter(offered)) {
      const button = element('button', pages[address][0]);
      button.onclick = () => go(address);
      button.setAttribute('aria-current', address === place ? 'page' : 'false');
      group.append(button);
    }
    nav.append(group);
  }
  // On a phone the sections are one row that scrolls sideways.
  const current = nav.querySelector('[aria-current=page]');
  if (current) nav.scrollLeft = current.offsetLeft - 16;
}
for (const button of document.querySelectorAll('[data-go]')) button.onclick = () => go(button.dataset.go);
