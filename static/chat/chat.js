/* 留言板 / 聊天室前端 */
(function () {
  'use strict';

  var root = document.getElementById('chatroom');
  if (!root) return;

  var API = String(root.getAttribute('data-api') || '').replace(/\/+$/, '');
  var listEl = document.getElementById('chat-list');
  var formEl = document.getElementById('chat-form');
  var nameEl = document.getElementById('chat-name');
  var contentEl = document.getElementById('chat-content');
  var sendEl = document.getElementById('chat-send');
  var statusEl = document.getElementById('chat-status');
  var replyBar = document.getElementById('chat-reply');
  var replyNameEl = document.getElementById('chat-reply-name');
  var replyCancelEl = document.getElementById('chat-reply-cancel');
  var defaultPlaceholder = contentEl.getAttribute('placeholder') || '说点什么…';
  var params = new URLSearchParams(window.location.search);
  var useSSE = !params.has('nosse');

  var NAME_KEY = 'dlcnatsuki.chat.name';
  var messages = [];
  var byId = {};
  var replyTo = null;
  var loadedOnce = false;

  // ---------- 小工具 ----------
  function setStatus(text, ok) {
    if (!statusEl) return;
    statusEl.textContent = text;
    statusEl.className = 'chat-status' + (ok === true ? ' ok' : ok === false ? ' err' : '');
  }

  function formatTime(iso) {
    var d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    var now = new Date();
    var diff = (now.getTime() - d.getTime()) / 1000;
    if (diff < 60) return '刚刚';
    if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前';
    var p = function (n) { return n < 10 ? '0' + n : '' + n; };
    if (d.toDateString() === now.toDateString()) {
      return p(d.getHours()) + ':' + p(d.getMinutes());
    }
    return (d.getMonth() + 1) + '-' + d.getDate() + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  function apiUrl(path) {
    return API + path;
  }

  function scrollToBottom() {
    listEl.scrollTop = listEl.scrollHeight;
  }

  // ---------- 数据 ----------
  function reindex() {
    byId = {};
    for (var i = 0; i < messages.length; i++) {
      byId[messages[i].id] = messages[i];
    }
  }

  function sortByTime(arr) {
    return arr.sort(function (a, b) {
      return new Date(a.created_at).getTime() - new Date(b.created_at).getTime();
    });
  }

  function childrenOf(id) {
    return messages.filter(function (m) { return m.parent_id === id; });
  }

  function roots() {
    return messages.filter(function (m) { return !m.parent_id || !byId[m.parent_id]; });
  }

  // ---------- 渲染 ----------
  function makeItem(m, depth) {
    var item = document.createElement('div');
    item.className = 'chat-item' + (depth > 0 ? ' is-reply' : '');
    item.dataset.id = m.id;
    if (depth > 0) {
      item.style.marginLeft = Math.min(depth, 3) * 18 + 'px';
    }

    var meta = document.createElement('div');
    meta.className = 'chat-meta';
    var name = document.createElement('span');
    name.className = 'chat-name';
    name.textContent = m.name;
    var time = document.createElement('span');
    time.className = 'chat-time';
    time.textContent = formatTime(m.created_at);
    meta.appendChild(name);
    meta.appendChild(time);

    var text = document.createElement('div');
    text.className = 'chat-text';
    text.textContent = m.content;

    var actions = document.createElement('div');
    actions.className = 'chat-actions';
    var replyBtn = document.createElement('button');
    replyBtn.type = 'button';
    replyBtn.className = 'chat-reply-btn';
    replyBtn.textContent = '回复';
    replyBtn.addEventListener('click', function () {
      startReply(m);
    });
    actions.appendChild(replyBtn);

    item.appendChild(meta);
    item.appendChild(text);
    item.appendChild(actions);
    return item;
  }

  function renderNode(parent, m, depth) {
    parent.appendChild(makeItem(m, depth));
    var kids = sortByTime(childrenOf(m.id));
    for (var i = 0; i < kids.length; i++) {
      if (kids[i].id === m.id) continue; // 防止异常数据自循环
      renderNode(parent, kids[i], depth + 1);
    }
  }

  function render() {
    listEl.innerHTML = '';
    var tops = sortByTime(roots());
    if (!tops.length) {
      var empty = document.createElement('div');
      empty.className = 'chat-empty';
      empty.textContent = '还没有人留言，来抢个沙发吧～';
      listEl.appendChild(empty);
      return;
    }
    var frag = document.createDocumentFragment();
    for (var i = 0; i < tops.length; i++) {
      renderNode(frag, tops[i], 0);
    }
    listEl.appendChild(frag);
  }

  // ---------- 回复 ----------
  function startReply(m) {
    replyTo = m;
    replyNameEl.textContent = m.name;
    replyBar.hidden = false;
    contentEl.placeholder = '回复 @' + m.name + '…';
    contentEl.focus();
    if (window.matchMedia && window.matchMedia('(max-width: 700px)').matches) {
      replyBar.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }

  function cancelReply() {
    replyTo = null;
    replyBar.hidden = true;
    contentEl.placeholder = defaultPlaceholder;
  }

  if (replyCancelEl) {
    replyCancelEl.addEventListener('click', cancelReply);
  }

  // ---------- 加载 ----------
  function load() {
    fetch(apiUrl('/api/messages'), { cache: 'no-store' })
      .then(function (res) {
        if (!res.ok) throw new Error('HTTP ' + res.status);
        return res.json();
      })
      .then(function (data) {
        messages = Array.isArray(data.messages) ? data.messages.slice() : [];
        reindex();
        render();
        setStatus('在线', true);
        if (!loadedOnce) {
          loadedOnce = true;
          scrollToBottom();
        }
      })
      .catch(function () {
        setStatus('暂时无法连接留言服务', false);
      });
  }

  function addMessage(m) {
    if (!m || !m.id || byId[m.id]) return;
    messages.push(m);
    byId[m.id] = m;
    render();
    scrollToBottom();
  }

  function removeMessage(id) {
    if (!id || !byId[id]) return;
    messages = messages.filter(function (m) { return m.id !== id; });
    reindex();
    render();
  }

  // ---------- SSE ----------
  function connectStream() {
    if (!window.EventSource) return false;
    try {
      var es = new EventSource(apiUrl('/api/stream'));
      es.onmessage = function (ev) {
        try {
          var data = JSON.parse(ev.data);
          if (data.type === 'message' && data.message) {
            addMessage(data.message);
          } else if (data.type === 'delete' && data.id) {
            removeMessage(data.id);
          }
        } catch (err) { /* 忽略坏消息 */ }
      };
      es.onopen = function () { setStatus('实时连接', true); };
      es.onerror = function () { setStatus('重连中…', false); };
      return true;
    } catch (err) {
      return false;
    }
  }

  // ---------- 发表 ----------
  formEl.addEventListener('submit', function (ev) {
    ev.preventDefault();

    var name = (nameEl.value || '').trim();
    var content = (contentEl.value || '').trim();

    if (!name) {
      setStatus('请先填写署名', false);
      nameEl.focus();
      return;
    }
    if (!content) {
      setStatus('写点内容再发送', false);
      contentEl.focus();
      return;
    }

    sendEl.disabled = true;
    sendEl.textContent = '发送中…';

    fetch(apiUrl('/api/messages'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: name,
        content: content,
        parent_id: replyTo ? replyTo.id : ''
      })
    })
      .then(function (res) {
        return res.json().catch(function () { return {}; }).then(function (data) {
          return { ok: res.ok, data: data, status: res.status };
        });
      })
      .then(function (r) {
        if (!r.ok) {
          throw new Error((r.data && r.data.error) || ('发送失败（' + r.status + '）'));
        }
        try { localStorage.setItem(NAME_KEY, name); } catch (err) {}
        contentEl.value = '';
        cancelReply();
        setStatus('发送成功', true);
        if (r.data && r.data.message) addMessage(r.data.message);
      })
      .catch(function (err) {
        setStatus(err && err.message ? err.message : '发送失败', false);
      })
      .finally(function () {
        sendEl.disabled = false;
        sendEl.textContent = '发送留言';
      });
  });

  // ---------- 初始化 ----------
  try {
    var saved = localStorage.getItem(NAME_KEY);
    if (saved) nameEl.value = saved;
  } catch (err) {}

  load();
  if (!useSSE || !connectStream()) {
    // 浏览器不支持 SSE 或带 ?nosse 时，退回轮询
    setInterval(load, 8000);
  }
})();
