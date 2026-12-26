'use strict';

const $ = id => document.getElementById(id);
const sdk = window.ZTEPlusSDK;
const rows = new Map();
const pushes = new Map();
let settings, previous;
const post = data => ({ method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });

function message(text, error = false) {
  $('notice').hidden = false;
  $('notice').className = error ? 'hint red' : 'hint blue';
  $('notice').textContent = text;
  sdk.toast(text, error ? 'err' : 'ok');
}

async function copy(url) {
  try {
    await navigator.clipboard.writeText(url);
    message('已复制播放地址');
  } catch {
    // Most LAN consoles run over HTTP and have no Clipboard API.
    const input = document.createElement('textarea');
    input.value = url;
    document.body.append(input);
    input.select();
    let copied = false;
    try { copied = document.execCommand('copy'); } catch {}
    input.remove();
    if (copied) message('已复制播放地址');
    else window.prompt('请手动复制播放地址', url);
  }
}

function edit() {
  const { config, interfaces } = settings;
  const select = $('iface');
  select.replaceChildren(...interfaces.map(name => new Option(name, name)));
  if (interfaces.includes(config.interface)) select.value = config.interface;
  else {
    select.add(new Option(interfaces.length ? '请选择接收接口' : '没有可用的组播网卡', ''), 0);
    select.value = '';
  }
  $('list').value = config.channels.map(ch => {
    const url = ch.protocol + '://@' + ch.group;
    return /[,#]/.test(ch.name) ? '#EXTINF:-1,' + ch.name + '\n' + url : ch.name + ',' + url;
  }).join('\n');
  $('error').textContent = '';
  $('editor').hidden = false;
  $('edit').hidden = true;
  $('cancel').hidden = !config.channels.length;
  select.required = !config.channels.length;
}

function filter() {
  const term = $('filter').value.trim().toLowerCase();
  let matches = 0;
  for (const { row, text } of rows.values()) {
    row.hidden = !text.includes(term);
    if (!row.hidden) matches++;
  }
  $('empty').hidden = matches > 0;
}

function addChannel(ch) {
  const path = '/' + ch.protocol + '/' + ch.group;
  const row = document.createElement('div');
  row.className = 'channel';
  const info = document.createElement('div');
  const title = document.createElement('strong');
  title.textContent = ch.name;
  const address = document.createElement('p');
  address.className = 'muted';
  address.textContent = ch.protocol.toUpperCase() + ' · ' + ch.group;
  info.append(title, address);
  const badge = document.createElement('span');
  badge.className = 'badge muted';
  badge.textContent = '待播放';
  const actions = document.createElement('div');
  actions.className = 'row';
  const probe = document.createElement('button');
  probe.className = 'btn';
  probe.textContent = '试收';
  probe.onclick = async () => {
    probe.disabled = true;
    probe.textContent = '试收中…';
    try {
      await sdk.api('probe?channel=' + encodeURIComponent(path), post({}));
      message(ch.name + ' 已收到有效的 MPEG-TS 数据');
      probe.textContent = '试收成功';
    } catch (e) {
      message(ch.name + ' · ' + e.message, true);
      probe.textContent = '重试';
    } finally { probe.disabled = false; }
  };
  const link = document.createElement('button');
  link.className = 'btn';
  link.textContent = '复制地址';
  link.onclick = () => copy(settings.base + path);
  actions.append(probe, link);
  row.append(info, badge, actions);
  rows.set(path, { row, badge, text: (ch.name + ' ' + path).toLowerCase() });
  $('channels').append(row);
}

function render(data) {
  settings = data;
  const { config } = data;
  const count = config.channels.length;
  $('subtitle').textContent = count ? config.interface + ' 接收 · HTTP / UDP 单播' : '先添加已有的 IPTV 组播频道';
  $('edit').disabled = false;
  $('edit').hidden = !count;
  $('editor').hidden = true;
  $('count').textContent = count;
  $('playlist').value = data.base + '/playlist.m3u';
  $('link').hidden = $('library').hidden = !count;
  $('limits').textContent = '按需入组，最后一个连接断开后自动退组。最多同时接收 ' +
    data.maxStreams + ' 路频道，共 ' + data.maxClients + ' 个连接，含试收。';
  rows.clear();
  $('channels').replaceChildren();
  $('filter').value = '';
  config.channels.forEach(addChannel);
  filter();
  renderPushes();
  if (!count) edit();
  else selectDevice();
}

async function refresh() {
  try {
    if (document.hidden) return;
    const st = await sdk.api('status');
    for (const [addr, badge] of pushes) {
      badge.textContent = st.pushes[addr] || '准备中';
      badge.className = 'badge ' + (badge.textContent === '发送中' ? 'green' : 'amber');
    }
    const now = performance.now();
    const active = Object.keys(st.active);
    $('streams').textContent = active.length;
    $('clients').textContent = st.clients;
    let delta = 0;
    for (const [path, { badge }] of rows) {
      const s = st.active[path];
      const prev = previous?.active[path];
      if (s && prev) delta += Math.max(0, s.bytes - prev.bytes);
      badge.className = 'badge ' + (!s ? 'muted' : s.bytes ? 'green' : 'amber');
      badge.textContent = !s ? '待播放' : !s.bytes ? '等待信号' : s.clients + ' 个连接';
      badge.title = s ? '队列丢包 ' + s.dropped + '，无效包 ' + s.invalid : '';
    }
    const rate = previous ? delta * 8 / (now - previous.time) / 1000 : 0;
    const unit = document.createElement('span');
    unit.textContent = ' Mbps';
    $('speed').replaceChildren(rate.toFixed(1), unit);
    previous = { active: st.active, time: now };
  } catch {
    for (const id of ['streams','clients','speed']) $(id).textContent = '—';
  } finally { setTimeout(refresh, 2500); }
}

$('edit').onclick = edit;
$('filter').oninput = filter;
$('copy').onclick = () => copy($('playlist').value);
$('cancel').onclick = () => { $('editor').hidden = true; $('edit').hidden = false; };
$('import').onclick = () => $('file').click();
$('file').onchange = async () => {
  const file = $('file').files[0];
  $('file').value = '';
  if (!file) return;
  if (file.size > 480 * 1024) { $('error').textContent = '文件不能超过 480 KiB'; return; }
  try {
    $('list').value = await file.text();
    $('error').textContent = '已读入文件，请检查后保存';
  } catch { $('error').textContent = '文件读取失败'; }
};
$('editor').onsubmit = async e => {
  e.preventDefault();
  const list = $('list').value.trim();
  if (!list && !settings.config.channels.length) { $('error').textContent = '请先填写频道'; return; }
  if (!list && !window.confirm('确认清空全部频道并断开播放连接？')) return;
  $('save').disabled = true;
  try {
    const data = await sdk.api('settings', post({ interface: $('iface').value, list }));
    render(data);
    message('已保存 ' + data.config.channels.length + ' 个频道');
  } catch (e) { $('error').textContent = e.message; }
  finally { $('save').disabled = false; }
};

sdk.api('settings').then(data => { render(data); refresh(); }).catch(e => message(e.message, true));

function renderPushes() {
  const { channels, targets = [] } = settings.config;
  $('push').hidden = !channels.length;
  $('add').disabled = targets.length >= 4;
  $('pushForm').hidden = true;
  $('add').textContent = '添加设备';
  $('pushError').textContent = '';
  $('targets').replaceChildren();
  pushes.clear();
  const sources = channels.map(ch => new Option(ch.name, '/' + ch.protocol + '/' + ch.group));
  $('source').replaceChildren(...sources);
  for (const t of targets) {
    const row = document.createElement('div');
    row.className = 'row between wrap';
    const info = document.createElement('div');
    info.textContent = (sources.find(o => o.value === t.channel)?.text || t.channel) + ' → ' + t.address;
    const badge = document.createElement('span');
    badge.className = 'badge muted';
    badge.textContent = '检查中';
    pushes.set(t.address, badge);
    const stop = document.createElement('button');
    stop.className = 'btn';
    stop.textContent = '停止推送';
    stop.onclick = () => updateTargets(targets.filter(item => item !== t));
    row.append(info, badge, stop);
    $('targets').append(row);
  }
}

async function updateTargets(targets) {
  const buttons = $('push').querySelectorAll('button');
  buttons.forEach(b => { b.disabled = true; });
  try {
    settings = await sdk.api('targets', post({ targets }));
    renderPushes();
    message('已更新定向推送');
  } catch (e) { $('pushError').textContent = e.message; }
  finally {
    buttons.forEach(b => { b.disabled = false; });
    $('add').disabled = pushes.size >= 4;
  }
}

$('add').onclick = () => {
  $('pushForm').hidden = !$('pushForm').hidden;
  $('add').textContent = $('pushForm').hidden ? '添加设备' : '取消';
  $('pushError').textContent = '';
};
$('pushForm').onsubmit = e => {
  e.preventDefault();
  const address = $('target').value.trim() + ':' + $('port').value;
  updateTargets([...(settings.config.targets || []), { channel: $('source').value, address }]);
};
function selectDevice() {
  const ip = new URLSearchParams(location.hash.slice(1)).get('ip');
  if (!ip || !/^\d{1,3}(\.\d{1,3}){3}$/.test(ip)) return;
  $('target').value = ip;
  if (!$('push').hidden && $('pushForm').hidden && !$('add').disabled) $('add').click();
}
window.addEventListener('hashchange', selectDevice);
