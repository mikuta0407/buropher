/* SPDX-License-Identifier: GPL-2.0-or-later
 * Copyright (C) 2026 mikuta0407 and Buropher contributors
 * ボード（カンバン）のカードの移動。Redmine には無い buropher の拡張 */
(function () {
  'use strict';

  document.addEventListener('DOMContentLoaded', function () {
    var board = document.getElementById('kanban');
    if (!board) return;
    var message = document.getElementById('kanban-message');
    var dragged = null; // { card, statuses: ids か null（問い合わせ中）, promise }

    var timer = 0;

    function show(kind, texts, card) {
      clearTimeout(timer);
      message.textContent = '';
      if (!texts.length) return;
      var box = document.createElement('div');
      box.className = 'flash ' + kind;
      box.textContent = texts.join(' ');
      if (kind === 'error' && card) {
        var a = document.createElement('a');
        a.href = card.querySelector('.kanban-card-subject a').href;
        a.textContent = '#' + card.dataset.id;
        box.append(' ', a);
      }
      message.append(box);
      if (kind === 'notice') timer = setTimeout(function () { message.textContent = ''; }, 4000);
    }

    // サーバーは {card, notice} / {statuses, message} / {errors} を JSON で返す
    function request(card, method, params) {
      var opts = { method: method, credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } };
      if (params) {
        var token = document.querySelector('meta[name="csrf-token"]');
        if (token) opts.headers['X-CSRF-Token'] = token.content;
        opts.body = new URLSearchParams(params);
      }
      return fetch(card.dataset.url, opts).then(function (res) {
        return res.json().then(function (data) {
          if (!res.ok) throw data.errors;
          return data;
        });
      }).catch(function (e) {
        throw Array.isArray(e) && e.length ? e : [board.dataset.error];
      });
    }

    function column(status) {
      return board.querySelector('.kanban-column[data-status="' + status + '"]');
    }

    function count(col, delta) {
      var el = col && col.querySelector('.kanban-count');
      if (el) el.textContent = Math.max(0, parseInt(el.textContent, 10) + delta);
    }

    // サーバーと同じ並び: 未完了は優先度の高い順、同じなら更新の新しい順。完了は新しい順
    function insert(col, card) {
      var list = col.querySelector('.kanban-cards');
      var next = Array.from(list.children).find(function (c) {
        return col.classList.contains('closed') || Number(c.dataset.priority) <= Number(card.dataset.priority);
      });
      list.insertBefore(card, next || null);
    }

    // card（新しいチケットなら null）を、サーバーが返したカードに替える。列が無ければ外すだけ
    function replace(card, html) {
      var tpl = document.createElement('template');
      tpl.innerHTML = html.trim();
      var fresh = tpl.content.firstElementChild;
      if (card && card.dataset.status === fresh.dataset.status && card.dataset.priority === fresh.dataset.priority) {
        card.replaceWith(fresh);
        return fresh;
      }
      if (card) {
        count(column(card.dataset.status), -1);
        card.remove();
      }
      var col = column(fresh.dataset.status);
      if (!col) return null;
      count(col, 1);
      insert(col, fresh);
      fresh.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      return fresh;
    }
    document.addEventListener('kanban:replace', function (e) {
      replace(board.querySelector('.kanban-card[data-id="' + e.detail.id + '"]'), e.detail.html);
    });

    function move(card, status) {
      var from = card.dataset.status;
      closeMenu();
      if (from === String(status)) return;
      card.classList.add('saving');
      request(card, 'PUT', { from: from, status_id: status, board: board.dataset.board }).then(function (data) {
        var fresh = replace(card, data.card);
        var button = fresh && fresh.querySelector('.kanban-card-move');
        if (button) button.focus({ preventScroll: true });
        show('notice', [data.notice]);
        document.dispatchEvent(new CustomEvent('kanban:moved', { detail: { id: card.dataset.id } }));
      }).catch(function (errors) {
        card.classList.remove('saving');
        show('error', errors, card);
      });
    }

    // ---- ドラッグ

    function mark() {
      board.querySelectorAll('.kanban-column').forEach(function (col) {
        var known = dragged && dragged.statuses;
        var own = dragged && col.dataset.status === dragged.card.dataset.status;
        var ok = known && dragged.statuses.includes(col.dataset.status);
        col.classList.toggle('drop-ok', !!ok);
        col.classList.toggle('drop-ng', !!known && !ok && !own);
        if (!dragged) col.classList.remove('drop-over');
      });
    }

    board.addEventListener('dragstart', function (e) {
      var card = e.target.closest && e.target.closest('.kanban-card[draggable="true"]');
      if (!card) return;
      closeMenu();
      var d = dragged = { card: card, statuses: null };
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('text/plain', '#' + card.dataset.id);
      card.classList.add('dragging');
      d.promise = request(card, 'GET').then(function (data) {
        d.statuses = data.statuses.map(function (s) { return String(s.id); });
        if (!d.statuses.length && data.message) show('error', [data.message], card);
        if (dragged === d) mark();
      }).catch(function () { /* 落としたときにサーバーが判定する */ });
    });

    board.addEventListener('dragend', function () {
      if (dragged) dragged.card.classList.remove('dragging');
      dragged = null;
      mark();
    });

    function target(e) {
      var col = dragged && e.target.closest('.kanban-column');
      if (!col || col.dataset.status === dragged.card.dataset.status) return null;
      return !dragged.statuses || dragged.statuses.includes(col.dataset.status) ? col : null;
    }

    board.addEventListener('dragover', function (e) {
      var col = target(e);
      board.querySelectorAll('.drop-over').forEach(function (c) { if (c !== col) c.classList.remove('drop-over'); });
      if (!col) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      col.classList.add('drop-over');
    });

    board.addEventListener('drop', function (e) {
      var col = target(e);
      if (!col) return;
      e.preventDefault();
      move(dragged.card, col.dataset.status);
    });

    // ---- メニュー（キーボードとタッチ操作用）

    function closeMenu(focus) {
      var menu = board.querySelector('.kanban-menu');
      if (!menu) return;
      var button = menu.closest('.kanban-card').querySelector('.kanban-card-move');
      menu.remove();
      button.setAttribute('aria-expanded', 'false');
      if (focus) button.focus();
    }

    function openMenu(card, button) {
      var menu = document.createElement('div');
      menu.className = 'kanban-menu';
      card.append(menu);
      button.setAttribute('aria-expanded', 'true');
      request(card, 'GET').then(function (data) {
        if (!data.statuses.length || data.message) {
          var p = document.createElement('div');
          p.textContent = data.message;
          menu.append(p);
        }
        data.statuses.forEach(function (s) {
          var b = document.createElement('button');
          b.type = 'button';
          b.textContent = s.name;
          b.addEventListener('click', function () { move(card, s.id); });
          menu.append(b);
        });
        var first = menu.querySelector('button');
        if (first && menu.isConnected) first.focus();
      }).catch(function (errors) {
        closeMenu();
        show('error', errors, card);
      });
    }

    document.addEventListener('click', function (e) {
      var button = e.target.closest('.kanban-card-move');
      if (button) {
        var open = button.getAttribute('aria-expanded') === 'true';
        closeMenu();
        if (!open) openMenu(button.closest('.kanban-card'), button);
      } else if (!e.target.closest('.kanban-menu')) {
        closeMenu();
      }
    });
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') closeMenu(true);
    });
  });
})();
