// The window's renderer. It draws the view model the Go side sends and sends
// her clicks back as actions. It holds no text of its own: every word on
// screen arrives in the view model, resolved from the catalog (REQ-GI-002),
// and is set with textContent only.
'use strict';

(function () {
  const NS = 'http://www.w3.org/2000/svg';

  // Lucide-style icons: 24 grid, 1.5 stroke, currentColor.
  const ICONS = {
    ok: [['path', 'M20 6 9 17l-5-5']],
    note: [['circle', '12', '12', '10'], ['path', 'M12 8v4'], ['path', 'M12 16h.01']],
    stop: [['path', 'M18 6 6 18'], ['path', 'm6 6 12 12']],
    fail: [['path', 'M18 6 6 18'], ['path', 'm6 6 12 12']],
    run: [['path', 'M21 12a9 9 0 1 1-6.219-8.56']],
    plan: [['path', 'M5 12h14']],
    wait: [['circle', '12', '12', '3']],
  };

  const $ = (id) => document.getElementById(id);

  function el(tag, cls) {
    const e = document.createElement(tag);
    if (cls) e.classList.add(cls);
    return e;
  }

  function icon(tone) {
    const wrap = el('span', 'icon');
    if (tone) wrap.classList.add('t-' + tone); // not the bare tone: .note is also a block class
    const parts = ICONS[tone];
    if (!parts) return wrap;
    const svg = document.createElementNS(NS, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    for (const p of parts) {
      const node = document.createElementNS(NS, p[0]);
      if (p[0] === 'path') node.setAttribute('d', p[1]);
      else { node.setAttribute('cx', p[1]); node.setAttribute('cy', p[2]); node.setAttribute('r', p[3]); }
      svg.appendChild(node);
    }
    wrap.appendChild(svg);
    return wrap;
  }

  function spans(target, list) {
    for (const s of list || []) {
      const node = s.b ? el('strong') : document.createTextNode(s.t);
      if (s.b) node.textContent = s.t;
      target.appendChild(node);
    }
    return target;
  }

  // --- the bridge: the Wails window, or the preview server ---------------
  function wails() { return window.go && window.go.gui && window.go.gui.App; }

  const bridge = wails()
    ? {
        view: () => wails().View(),
        act: (id, value) => wails().Act(id, value || ''),
        listen: (cb) => window.runtime.EventsOn('view', cb),
      }
    : {
        view: () => fetch('/api/view' + location.search).then((r) => r.json()),
        act: (id, value) => fetch('/api/act' + location.search, {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ id: id, value: value || '' }),
        }),
        listen: (cb) => {
          if (new URLSearchParams(location.search).has('scene')) return;
          setInterval(() => bridge.view().then(cb), 300);
        },
      };

  // An action the program refused is logged, and the page drawn again: the
  // program puts what she needs to know (a note, the button kept) on the page.
  function act(id, value) {
    document.body.classList.add('acting');
    Promise.resolve(bridge.act(id, value))
      .catch((err) => console.error('act ' + id + ':', err))
      .then(() => bridge.view())
      .then(render)
      .catch((err) => console.error('view:', err))
      .finally(() => document.body.classList.remove('acting'));
  }

  // --- blocks -------------------------------------------------------------
  function block(b) {
    switch (b.kind) {
      case 'lead': return spans(el('p', 'lead'), b.spans);
      case 'text': return spans(el('p', 'text'), b.spans);
      case 'group': return spans(el('h2', 'group'), b.spans);
      case 'note': {
        const p = el('p', 'note');
        if (b.tone) p.classList.add(b.tone);
        p.appendChild(icon(b.tone));
        p.appendChild(spans(el('span'), b.spans));
        return p;
      }
      case 'list': {
        const ul = el('ul', 'list');
        for (const r of b.rows || []) {
          const li = el('li', 'row');
          li.appendChild(icon(r.tone));
          const label = el('span', 'row-label');
          label.textContent = r.label;
          li.appendChild(label);
          if (r.value && r.value.length) {
            li.appendChild(spans(el('span', 'row-value'), r.value));
          } else {
            li.classList.add('only-label');
          }
          ul.appendChild(li);
        }
        return ul;
      }
      case 'bullets':
      case 'steps': {
        const list = el(b.kind === 'steps' ? 'ol' : 'ul', b.kind);
        for (const item of b.items || []) list.appendChild(spans(el('li'), item));
        return list;
      }
      case 'choice': {
        const box = el('div', 'choice');
        box.setAttribute('role', 'radiogroup');
        for (const o of b.options || []) {
          const row = el('div', 'option');
          row.setAttribute('role', 'radio');
          row.setAttribute('aria-checked', o.selected ? 'true' : 'false');
          row.tabIndex = 0;
          if (o.selected) row.classList.add('selected');
          row.appendChild(el('span', 'box'));
          const t = el('span');
          t.textContent = o.label;
          row.appendChild(t);
          row.addEventListener('click', () => act(b.name, o.id));
          box.appendChild(row);
        }
        return box;
      }
      case 'check': {
        const row = el('div', 'check');
        row.setAttribute('role', 'checkbox');
        row.setAttribute('aria-checked', b.checked ? 'true' : 'false');
        row.tabIndex = 0;
        if (b.checked) row.classList.add('checked');
        row.appendChild(el('span', 'box'));
        row.appendChild(spans(el('span'), b.spans));
        row.addEventListener('click', () => act('optional', b.name + '=' + (!b.checked)));
        return row;
      }
      case 'picture': {
        const fig = el('figure', 'picture');
        if (b.image) {
          const img = el('img');
          img.src = b.image;
          img.alt = '';
          fig.appendChild(img);
        } else {
          const ph = el('div', 'placeholder');
          ph.textContent = b.placeholder || '';
          fig.appendChild(ph);
        }
        const cap = el('figcaption');
        cap.textContent = b.caption || '';
        fig.appendChild(cap);
        return fig;
      }
      case 'code': {
        const c = el('div', 'code');
        c.textContent = b.code || '';
        return c;
      }
      case 'secret': {
        const wrap = el('div', 'secret');
        const input = el('input');
        input.type = 'password';
        input.autocomplete = 'off';
        input.spellcheck = false;
        const btn = el('button');
        btn.textContent = b.button || '';
        const send = () => { const v = input.value; input.value = ''; act(b.action, v); };
        btn.addEventListener('click', send);
        input.addEventListener('keydown', (e) => { if (e.key.toLowerCase() === 'enter') send(); });
        wrap.appendChild(input);
        wrap.appendChild(btn);
        return wrap;
      }
    }
    return el('div');
  }

  function renderBlocks(target, list) {
    target.replaceChildren(...list.map(block));
  }

  function button(a) {
    const b = el('button');
    if (a.primary) b.classList.add('primary');
    if (a.quiet) b.classList.add('quiet');
    b.textContent = a.label;
    b.disabled = !!a.disabled;
    b.addEventListener('click', () => act(a.id));
    return b;
  }

  function renderActions(target, actions) {
    const quiet = actions.filter((a) => a.quiet).map(button);
    const loud = actions.filter((a) => !a.quiet).map(button);
    target.replaceChildren(...quiet, el('span', 'spacer'), ...loud);
  }

  function renderRail(rail) {
    const nav = $('rail');
    nav.replaceChildren(...(rail || []).map((r) => {
      const item = el('div', 'rail-item');
      item.classList.add(r.state);
      const n = el('span', 'rail-n');
      n.textContent = String(r.n).padStart(2, '0');
      const label = el('span');
      label.textContent = r.label;
      item.appendChild(n);
      item.appendChild(label);
      return item;
    }));
  }

  function renderDialog(d) {
    const dlg = $('dialog');
    if (!d) { dlg.hidden = true; return; }
    const body = $('dialog-body');
    body.replaceChildren(spans(el('p', 'dialog-head'), d.spans), ...(d.blocks || []).map(block));
    renderActions($('dialog-actions'), d.actions || []);
    dlg.hidden = false;
  }

  let lastPage = '';
  function render(vm) {
    if (!vm || !vm.page) return;
    document.documentElement.lang = vm.lang;
    document.title = vm.windowTitle;
    $('eyebrow').textContent = vm.stepLabel;
    $('title').textContent = vm.title;
    renderRail(vm.rail);
    $('rail').hidden = !(vm.rail && vm.rail.length);
    const main = document.querySelector('.main');
    const keep = vm.page === lastPage ? main.scrollTop : 0;
    renderBlocks($('blocks'), vm.blocks || []);
    main.scrollTop = keep;
    lastPage = vm.page;
    renderActions($('actions'), vm.actions || []);
    $('busy').hidden = !vm.busy;
    renderDialog(vm.dialog);
    document.body.dataset.page = vm.page;
    document.body.dataset.ready = 'true';
  }

  bridge.listen(render);
  bridge.view().then(render).catch(() => {});
})();
