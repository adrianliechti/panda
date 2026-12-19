'use strict';

// The frontend: its panels in tabs, under a toolbar with the element
// picker and the console's error and warning counts.

const PANELS = [
  { id: 'elements', title: 'Elements', panel: Elements },
  { id: 'console', title: 'Console', panel: Console },
  { id: 'network', title: 'Network', panel: Network },
  { id: 'application', title: 'Application', panel: Application },
];

const App = {
  current: null,
  picking: false,

  start() {
    const app = document.getElementById('app');
    this.tabs = h('div.main-tabs');
    this.picker = h('button.toolbar-button.picker', { title: 'Select an element in the page to inspect it (⇧⌘C)', onclick: () => this.togglePicker() }, icon('picker'));
    this.errors = h('button.count.count-error', { title: 'Errors: open the console', onclick: () => this.show('console') });
    this.warnings = h('button.count.count-warning', { title: 'Warnings: open the console', onclick: () => this.show('console') });
    const header = h('div.main-toolbar', this.picker, h('div.toolbar-sep'), this.tabs, h('div.toolbar-spacer'), this.errors, this.warnings);
    this.body = h('div.main-body');
    for (const p of PANELS) {
      const el = p.panel.create();
      el.classList.add('panel');
      el.style.display = 'none';
      p.el = el;
      this.body.append(el);
      const tab = h('div.main-tab', { onclick: () => this.show(p.id) }, p.title);
      p.tab = tab;
      this.tabs.append(tab);
    }
    this.toastEl = h('div.toast');
    app.append(header, this.body, this.toastEl);
    this.updateCounts();

    DevTools.on('DOM.inspectModeChanged', (p) => this.setPicking(p.enabled));
    DevTools.on('Page.navigated', (p) => { document.title = 'DevTools – ' + p.url; });
    DevTools.on('Page.lifecycle', (p) => { if (p.title) document.title = 'DevTools – ' + p.title; });
    DevTools.onConnect(() => this.enable());
    addEventListener('keydown', (e) => this.key(e));

    this.show(location.hash.slice(1) || store.get('panel', 'elements'));
    DevTools.connect();
  },

  enable() {
    DevTools.call('Inspector.enable').then((r) => {
      document.title = 'DevTools – ' + (r.title || r.url);
      Elements.reset();
      Console.reset(r.console);
      Network.reset(r.network, r.navigationStart, r.lifecycle);
      Application.reset();
      this.setPicking(!!r.inspecting);
      const p = PANELS.find((x) => x.id === this.current);
      if (p && p.panel.onshow) p.panel.onshow();
    }).catch((e) => this.toast(e.message));
  },

  show(id) {
    const p = PANELS.find((x) => x.id === id) || PANELS[0];
    if (this.current === p.id) return;
    this.current = p.id;
    store.set('panel', p.id);
    for (const x of PANELS) {
      x.el.style.display = x === p ? '' : 'none';
      x.tab.classList.toggle('selected', x === p);
    }
    if (DevTools.connected && p.panel.onshow) p.panel.onshow();
  },

  togglePicker(on) {
    const enable = on === undefined ? !this.picking : on;
    if (enable) this.show('elements');
    DevTools.call('DOM.setInspectMode', { enabled: enable }).then((r) => {
      if (enable && r && r.supported === false) {
        DevTools.call('DOM.setInspectMode', { enabled: false }).catch(() => {});
        this.toast('The element picker needs the page’s window: select the element in the tree.');
      }
    }).catch((e) => this.toast(e.message));
    if (enable) Elements.ensureLoaded();
  },

  setPicking(on) {
    this.picking = on;
    this.picker.classList.toggle('on', on);
  },

  updateCounts() {
    const c = Console.counts || { error: 0, warning: 0 };
    clear(this.errors).append(icon('error'), String(c.error));
    clear(this.warnings).append(icon('warning'), String(c.warning));
    this.errors.style.display = c.error ? '' : 'none';
    this.warnings.style.display = c.warning ? '' : 'none';
  },

  toast(text) {
    this.toastEl.textContent = text;
    this.toastEl.classList.add('show');
    clearTimeout(this.toastTimer);
    this.toastTimer = setTimeout(() => this.toastEl.classList.remove('show'), 3500);
  },

  key(e) {
    const mod = e.metaKey || e.ctrlKey;
    if (mod && e.shiftKey && (e.key === 'c' || e.key === 'C')) {
      e.preventDefault();
      this.togglePicker();
    } else if (mod && (e.key === '[' || e.key === ']')) {
      e.preventDefault();
      const i = PANELS.findIndex((x) => x.id === this.current);
      this.show(PANELS[(i + (e.key === ']' ? 1 : PANELS.length - 1)) % PANELS.length].id);
    } else if (e.key === 'Escape' && this.picking) {
      this.togglePicker(false);
    }
  },
};

// What the host may call.
DevTools.showPanel = (id) => App.show(id);
DevTools.togglePicker = (on) => App.togglePicker(on);
DevTools.focusConsole = () => { App.show('console'); Console.input.focus(); };

if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => App.start());
else App.start();
