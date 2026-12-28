/* SPDX-License-Identifier: GPL-2.0-or-later
 * Copyright (C) 2026 mikuta0407 and Buropher contributors
 * ワークスペース（横に開く詳細・その場での編集・追加・絞り込み）。カードの移動は kanban.js */
(function () {
  'use strict';

  document.addEventListener('DOMContentLoaded', function () {
    var panel = document.getElementById('ws-panel');
    var board = document.getElementById('kanban');
    var message = document.getElementById('kanban-message');
    var main = document.getElementById('ws-main');
    var side = document.getElementById('ws-side');
    var opener = null; // 詳細を閉じたときにフォーカスを戻す要素
    var seq = 0; // 後から開いたものだけを表示する
    var timer = 0;

    // 保存できない環境では、この画面だけで使う
    function read(key) { try { return localStorage.getItem(key); } catch (e) { return null; } }
    function store(key, value) { try { localStorage.setItem(key, value); } catch (e) { /* 覚えない */ } }

    function notify(kind, text) {
      clearTimeout(timer);
      message.textContent = '';
      var box = document.createElement('div');
      box.className = 'flash ' + kind;
      box.textContent = text;
      message.append(box);
      timer = setTimeout(function () { box.remove(); }, kind === 'error' ? 12000 : 3000);
    }

    // サーバーは {id, title, panel, card} か {errors} を JSON で返す
    function request(url, method, params) {
      var opts = { method: method, credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest', Accept: 'application/json' } };
      if (params) {
        params.append('board', board ? board.dataset.board : '');
        opts.headers['X-CSRF-Token'] = document.querySelector('meta[name="csrf-token"]').content;
        opts.body = params;
      }
      return fetch(url, opts).then(function (res) {
        return res.json().then(function (data) {
          if (!res.ok) throw Object.assign(data.errors || [], { status: res.status });
          return data;
        });
      }).catch(function (e) {
        throw { status: e && e.status, text: Array.isArray(e) && e.length ? e.join(' ') : panel.dataset.failed };
      });
    }

    // ---- カード

    // ボードのカード、または他の画面の行
    function cardOf(id) { return main.querySelector('[data-id="' + id + '"]'); }

    function markSelected() {
      var id = current();
      main.querySelectorAll('.kanban-card, #ws-view [data-id]').forEach(function (c) { c.classList.toggle('selected', c.dataset.id === id); });
    }

    function putCard(html, id) {
      document.dispatchEvent(new CustomEvent('kanban:replace', { detail: { id: id, html: html } }));
      narrow();
      markSelected();
      recount();
      refresh();
    }

    // ボード以外の画面は、チケットを変えたら中身を読み直す（並びや件数も変わるため）
    var refreshing = 0;
    function refresh() {
      var n = ++refreshing;
      if (!document.getElementById('ws-view')) return;
      var u = new URL(location.href);
      u.searchParams.delete('issue');
      fetch(u, { credentials: 'same-origin' }).then(function (res) { return res.ok ? res.text() : ''; }).then(function (html) {
        var fresh = html && new DOMParser().parseFromString(html, 'text/html').getElementById('ws-view');
        if (!fresh || n !== refreshing) return;
        var old = document.getElementById('ws-view');
        var top = old.scrollTop;
        old.replaceWith(document.adoptNode(fresh));
        fresh.scrollTop = top;
        markSelected();
      }).catch(function () { /* 次に開いたときに合う */ });
    }

    // ---- 詳細

    function issue() { return panel.querySelector('.ws-issue'); }
    function current() { return panel.hidden || !issue() ? '' : issue().dataset.id; }

    function dirty() {
      return Array.from(panel.querySelectorAll('.ws-editor:not([hidden]) textarea, .ws-comment-form textarea')).some(function (t) {
        return t.value.trim() !== t.defaultValue.trim();
      });
    }
    function mayLeave() { return panel.hidden || !dirty() || confirm(panel.dataset.discard); }

    // 書きかけのコメントと、開いている他の編集欄を保ったまま入れ替える
    function render(html, keep) {
      var old = keep && issue();
      var top = panel.scrollTop;
      var tpl = document.createElement('template');
      tpl.innerHTML = html;
      var fresh = tpl.content.querySelector('.ws-issue');
      if (old) {
        fresh.querySelector('.ws-history')?.toggleAttribute('open', !!old.querySelector('.ws-history[open]'));
        var from = old.querySelector('.ws-comment-form textarea');
        var to = fresh.querySelector('.ws-comment-form textarea');
        if (from && to && keep !== 'comment') to.value = from.value;
      }
      panel.replaceChildren(fresh);
      if (fresh.querySelector('.ws-section[data-check]')) {
        fresh.querySelectorAll('.ws-section[data-check] .task-list-item-checkbox').forEach(function (c) { c.disabled = false; });
      }
      fresh.querySelectorAll('select, .ws-fields input, textarea.ws-subject').forEach(function (el) { el.dataset.was = el.value; });
      panel.scrollTop = old ? top : 0;
      grow();
    }

    // field-sizing に対応していないブラウザでは、題名の欄の高さを合わせる
    function grow() {
      var s = panel.querySelector('textarea.ws-subject');
      if (!s || CSS.supports('field-sizing', 'content')) return;
      s.style.height = 'auto';
      s.style.height = s.scrollHeight + 2 + 'px';
    }

    function pageURL(id) {
      var u = new URL(location.href);
      if (id) u.searchParams.set('issue', id); else u.searchParams.delete('issue');
      return u;
    }

    function open(id, history_) {
      if (!mayLeave()) return;
      var n = ++seq;
      if (panel.hidden) opener = document.activeElement;
      panel.classList.add('loading');
      request(panel.dataset.issues.replace(/\/$/, '') + '/' + id + '/workspace', 'GET').then(function (data) {
        if (n !== seq) return;
        panel.hidden = false;
        render(data.panel);
        if (history_ !== false) history.pushState({ issue: id }, '', pageURL(id));
        panel.focus({ preventScroll: true });
        markSelected();
      }).catch(function (e) {
        if (n === seq) notify('error', e.text);
      }).finally(function () { if (n === seq) panel.classList.remove('loading'); });
    }

    function close(history_) {
      if (panel.hidden || !mayLeave()) return false;
      seq++;
      var id = current();
      panel.hidden = true;
      panel.classList.remove('loading');
      panel.replaceChildren();
      markSelected();
      if (history_ !== false) history.pushState({}, '', pageURL(null));
      var back = opener && opener.isConnected && opener !== document.body ? opener : cardOf(id)?.querySelector('a');
      if (back) back.focus({ preventScroll: true });
      return true;
    }

    window.addEventListener('popstate', function () {
      var id = new URL(location.href).searchParams.get('issue');
      if (id === (current() || null)) return;
      if (id) open(id, false);
      else if (!close(false)) history.pushState({ issue: current() }, '', pageURL(current()));
    });
    window.addEventListener('beforeunload', function (e) { if (!panel.hidden && dirty()) e.preventDefault(); });

    // 保存は 1 つずつ順に送る（前の保存で版が進むため）
    var queue = Promise.resolve();
    function save(params, keep) {
      var id = current();
      return queue = queue.catch(function () {}).then(function () {
        if (current() !== id) return null;
        if (keep !== 'comment') params.set('issue[lock_version]', issue().dataset.lock);
        panel.classList.add('loading');
        return request(issue().dataset.url, 'PUT', params).then(function (data) {
          if (data.gone) {
            cardOf(id)?.remove();
            recount();
            refresh();
            if (current() === id) { panel.replaceChildren(); panel.hidden = true; history.pushState({}, '', pageURL(null)); }
            notify('notice', panel.dataset.gone);
            return data;
          }
          if (current() === id) render(data.panel, keep || true);
          putCard(data.card, id);
          return data;
        });
      }).finally(function () { panel.classList.remove('loading'); });
    }
    function fail(e) {
      if (e.status === 409 && current() && !dirty()) {
        // 書きかけが無ければ、今の内容に読み込み直す
        open(current(), false);
        notify('error', panel.dataset.reloaded);
      } else notify('error', e.text);
    }

    panel.addEventListener('change', function (e) {
      var el = e.target;
      if (el.matches('.task-list-item-checkbox')) {
        var section = el.closest('.ws-section');
        var p = new URLSearchParams({ section: section.dataset.section, on: el.checked ? '1' : '0',
          check: Array.from(section.querySelectorAll('.task-list-item-checkbox')).indexOf(el) });
        save(p).then(function () {
          panel.querySelectorAll('.ws-section[data-section="' + p.get('section') + '"] .task-list-item-checkbox')[p.get('check')]?.focus({ preventScroll: true });
        }).catch(function (x) { el.checked = !el.checked; fail(x); });
      } else if (el.matches('.ws-fields select, .ws-fields input[type="date"], .ws-subject')) {
        if (el.matches('.ws-subject')) el.value = el.value.replace(/\s*\n\s*/g, ' ').trim();
        if (el.value === el.dataset.was) return;
        var q = new URLSearchParams();
        q.set('issue[' + el.name + ']', el.value);
        save(q).then(function () {
          if (el.id) document.getElementById(el.id)?.focus({ preventScroll: true });
        }).catch(function (x) { el.value = el.dataset.was; fail(x); });
      }
    });

    panel.addEventListener('submit', function (e) {
      var form = e.target;
      e.preventDefault();
      var button = form.querySelector('[type="submit"]');
      var p = new URLSearchParams();
      var keep = true;
      if (form.matches('.ws-comment-form')) {
        p.set('issue[notes]', form.notes.value);
        keep = 'comment';
      } else {
        p.set('section', form.dataset.section);
        p.set('text', form.text.value);
      }
      button.disabled = true;
      save(p, keep).catch(function (x) { button.disabled = false; fail(x); });
    });

    function edit(form, on) {
      form.hidden = !on;
      form.closest('.ws-section')?.classList.toggle('editing', on);
      if (on) form.text.focus();
    }

    panel.addEventListener('click', function (e) {
      var copy = e.target.closest('.copy-pre-content-link');
      if (copy) {
        e.preventDefault();
        var pre = copy.parentElement.querySelector('pre');
        if (navigator.clipboard) navigator.clipboard.writeText(pre.innerText.replace(/\n$/, '')).then(function () { notify('notice', panel.dataset.copied); });
        return;
      }
      var b = e.target.closest('button');
      if (b && b.matches('.ws-close')) { close(); return; }
      if (b && b.matches('.ws-edit')) { edit(b.closest('.ws-section').querySelector('.ws-editor'), true); return; }
      if (b && b.matches('.ws-cancel')) {
        var f = b.closest('.ws-editor');
        f.text.value = f.text.defaultValue;
        edit(f, false);
        return;
      }
      if (b && b.matches('.ws-add-section')) {
        var form = panel.querySelector('.ws-add-sections + .ws-editor');
        var head = '## ' + b.dataset.title + '\n\n';
        form.text.value = (form.text.value.trim() ? form.text.value.trimEnd() + '\n\n' : '') + head + (b === b.parentElement.firstElementChild ? '- [ ] ' : '');
        edit(form, true);
        form.text.setSelectionRange(form.text.value.length, form.text.value.length);
      }
    });

    panel.addEventListener('keydown', function (e) {
      if (e.isComposing) return;
      if (e.key === 'Enter' && e.target.matches('.ws-subject')) { e.preventDefault(); e.target.blur(); }
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && e.target.form) { e.preventDefault(); e.target.form.requestSubmit(); }
    });
    panel.addEventListener('input', function (e) { if (e.target.matches('.ws-subject')) grow(); });

    // ---- チケットへのリンクとカード

    var wikiPath = new RegExp('^(' + new URL(panel.dataset.root, location.href).pathname + '[^/]+)/wiki(?:/([^/]+))?$');
    var issuePath = new RegExp('^' + new URL(panel.dataset.issues, location.href).pathname.replace(/\/?$/, '/') + '(\\d+)$');
    document.addEventListener('click', function (e) {
      if (e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      var a = e.target.closest('a[href]');
      var card = e.target.closest('.kanban-card, #ws-view [data-id]');
      if (a) {
        var u = new URL(a.href, location.href);
        if (u.origin !== location.origin || a.matches('.ws-original') || a.target) return;
        // Wiki へのリンクは、文書の画面で開く（索引や出力などは元の画面）
        var w = !u.search && u.pathname.match(wikiPath);
        if (w && !/^(index|date_index|export|new)$|\.(pdf|html|txt)$/.test(w[2] || '')) {
          e.preventDefault();
          location.href = w[1] + '/workspace/docs' + (w[2] ? '/' + w[2] : '') + u.hash;
          return;
        }
        var m = u.pathname.match(issuePath);
        if (!m) return;
        e.preventDefault();
        open(m[1]);
      } else if (card && !e.target.closest('button, .kanban-menu') && !getSelection().toString()) {
        open(card.dataset.id);
      }
    });
    document.addEventListener('kanban:moved', function (e) {
      narrow();
      recount();
      if (current() === String(e.detail.id)) open(e.detail.id, false);
    });

    // ---- 追加

    board?.addEventListener('click', function (e) {
      var add = e.target.closest('.ws-add');
      var cancel = e.target.closest('.ws-new .ws-cancel');
      if (!add && !cancel) return;
      var form = e.target.closest('.kanban-column').querySelector('.ws-new');
      form.hidden = cancel || !form.hidden;
      if (!form.hidden) {
        // 前に選んだ追加先
        var last = read('workspace-target');
        if (form.project && Array.from(form.project.options).some(function (o) { return o.value === last; })) form.project.value = last;
        form.subject.focus();
      }
      else form.closest('.kanban-column').querySelector('.ws-add').focus();
    });
    board?.addEventListener('submit', function (e) {
      var form = e.target;
      e.preventDefault();
      var button = form.querySelector('[type="submit"]');
      button.disabled = true;
      var project = form.project && form.project.value;
      if (project) store('workspace-target', project);
      request(project || board.dataset.create, 'POST', new URLSearchParams({ subject: form.subject.value.replace(/\s*\n\s*/g, ' ').trim(),
        status_id: form.closest('.kanban-column').dataset.status })).then(function (data) {
        form.subject.value = '';
        if (data.gone) { notify('notice', panel.dataset.gone); return; }
        putCard(data.card, data.id);
        notify('notice', data.title);
        form.subject.focus();
      }).catch(fail).finally(function () { button.disabled = false; });
    });
    board?.addEventListener('keydown', function (e) {
      if (!e.target.matches('.ws-new textarea') || e.isComposing) return;
      if (e.key === 'Enter') { e.preventDefault(); e.target.form.requestSubmit(); }
    });

    // ---- 絞り込み

    var text = document.getElementById('ws-text');
    function narrow() {
      if (!board) return;
      var words = text.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
      board.querySelectorAll('.kanban-card').forEach(function (c) {
        var s = ('#' + c.dataset.id + ' ' + c.querySelector('.kanban-card-subject').textContent + ' ' +
          (c.querySelector('.kanban-card-project')?.textContent || '')).toLowerCase();
        c.hidden = !words.every(function (w) { return s.includes(w); });
      });
    }
    text?.addEventListener('input', narrow);
    var filters = document.getElementById('ws-filters');
    // ボードの題名での絞り込みは、画面の中だけで行う
    text?.addEventListener('keydown', function (e) { if (e.key === 'Enter') e.preventDefault(); });
    filters?.addEventListener('submit', function () {
      // 選んでいないものは URL に付けない
      filters.querySelectorAll('select, input[name]').forEach(function (s) { s.disabled = !s.value; });
    });
    filters?.addEventListener('change', function (e) { if (e.target.matches('select')) filters.requestSubmit(); });
    window.addEventListener('pageshow', function () {
      filters?.querySelectorAll('select, input[name]').forEach(function (s) { s.disabled = false; });
      narrow();
    });

    // ---- 外枠

    // 件数は変えるたびに読み直す（続けて変えたときは最後の 1 回だけ）
    var projects = document.getElementById('ws-projects');
    var counting = 0;
    function recount() {
      clearTimeout(counting);
      counting = setTimeout(function () {
        request(projects.dataset.counts, 'GET').then(function (data) {
          projects.querySelectorAll('a[data-project]').forEach(function (a) {
            if (a.dataset.project in data) a.querySelector('.ws-count').textContent = data[a.dataset.project];
          });
        }).catch(function () { /* 件数は次に開いたときに合う */ });
      }, 300);
    }

    // 開いたサブプロジェクトを覚える。今のプロジェクトの親は常に開いて出す
    var opened = (read('workspace-open') || '').split(',').filter(Boolean);
    projects.querySelectorAll('.ws-toggle').forEach(function (b) {
      if (opened.includes(b.dataset.id)) b.setAttribute('aria-expanded', 'true');
    });
    projects.addEventListener('click', function (e) {
      var b = e.target.closest('.ws-toggle');
      if (!b) return;
      var on = b.getAttribute('aria-expanded') !== 'true';
      b.setAttribute('aria-expanded', String(on));
      opened = opened.filter(function (id) { return id !== b.dataset.id; }).concat(on ? [b.dataset.id] : []);
      store('workspace-open', opened.join(','));
    });
    document.getElementById('ws-project-filter')?.addEventListener('input', function (e) {
      var w = e.target.value.trim().toLowerCase();
      projects.classList.toggle('narrowed', !!w);
      Array.from(projects.querySelectorAll('li')).reverse().forEach(function (li) {
        li.hidden = !!w && !li.dataset.name.toLowerCase().includes(w) && !li.querySelector('li:not([hidden])');
      });
    });
    projects.querySelector('.current')?.scrollIntoView({ block: 'nearest' });

    document.getElementById('ws-theme').addEventListener('click', function () {
      var t = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
      document.documentElement.dataset.theme = t;
      store('workspace-theme', t);
    });
    document.getElementById('ws-home')?.addEventListener('change', function (e) { e.target.form.submit(); });
    var menu = document.getElementById('ws-menu');
    function toggleSide(on) {
      side.classList.toggle('open', on);
      menu.setAttribute('aria-expanded', String(on));
      if (on) (projects.querySelector('.current') || projects.querySelector('a')).focus();
    }
    menu.addEventListener('click', function (e) { e.stopPropagation(); toggleSide(!side.classList.contains('open')); });
    document.addEventListener('click', function (e) { if (side.classList.contains('open') && !side.contains(e.target)) toggleSide(false); });

    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || e.isComposing || document.querySelector('.kanban-menu')) return;
      var editor = e.target.closest && e.target.closest('.ws-editor, .ws-new');
      if (side.classList.contains('open')) { toggleSide(false); menu.focus(); }
      else if (editor) {
        // 書きかけがあれば、誤って消さないように何もしない
        if (editor.querySelector('textarea').value.trim() === editor.querySelector('textarea').defaultValue.trim()) editor.querySelector('.ws-cancel').click();
      } else close();
    });

    var first = new URL(location.href).searchParams.get('issue');
    if (/^\d+$/.test(first || '')) open(first, false);
  });
})();
