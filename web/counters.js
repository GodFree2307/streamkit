(() => {
  const presetBar = document.querySelector('#cnt-presets')
  const listEl = document.querySelector('#cnt-list')
  const obsDockBtn = document.querySelector('#cnt-add-dock')
  const globalStatus = document.querySelector('#cnt-global-status')

  const form = document.querySelector('#cnt-form')
  const formTitle = document.querySelector('#cnt-form-title')
  const idInput = document.querySelector('#cnt-id')
  const nameInput = document.querySelector('#cnt-name')
  const kindSelect = document.querySelector('#cnt-kind')
  const cmdInput = document.querySelector('#cnt-command')
  const roleSelect = document.querySelector('#cnt-role')
  const prefixInput = document.querySelector('#cnt-prefix')
  const suffixInput = document.querySelector('#cnt-suffix')
  const initInput = document.querySelector('#cnt-initial')
  const stepInput = document.querySelector('#cnt-step')
  const minInput = document.querySelector('#cnt-min')
  const maxInput = document.querySelector('#cnt-max')
  const onlyLiveBox = document.querySelector('#cnt-only-live')
  const themeSelect = document.querySelector('#cnt-theme')
  const accentInput = document.querySelector('#cnt-accent')
  const textColorInput = document.querySelector('#cnt-text-color')
  const bgColorInput = document.querySelector('#cnt-bg-color')
  const zeroSoundSelect = document.querySelector('#cnt-zero-sound')
  const zeroTextInput = document.querySelector('#cnt-zero-text')
  const zeroChatInput = document.querySelector('#cnt-zero-chat')
  const zeroSceneInput = document.querySelector('#cnt-zero-scene')
  const saveBtn = document.querySelector('#cnt-save')
  const cancelBtn = document.querySelector('#cnt-cancel')
  const formStatus = document.querySelector('#cnt-form-status')

  const previewSection = document.querySelector('#cnt-detail-section')
  const previewTitle = document.querySelector('#cnt-detail-title')
  const previewFrame = document.querySelector('#cnt-preview-frame')
  const overlayUrlEl = document.querySelector('#cnt-overlay-url')
  const copyUrlBtn = document.querySelector('#cnt-copy-url')
  const addObsBtn = document.querySelector('#cnt-add-obs')
  const testZeroBtn = document.querySelector('#cnt-test-zero')
  const detailStatus = document.querySelector('#cnt-detail-status')

  const bindingList = document.querySelector('#cnt-bindings-list')
  const bindForm = document.querySelector('#cnt-bind-form')
  const bindEventSelect = document.querySelector('#cnt-bind-event')
  const bindModeSelect = document.querySelector('#cnt-bind-mode')
  const bindUnitInput = document.querySelector('#cnt-bind-unit')
  const bindDeltaInput = document.querySelector('#cnt-bind-delta')
  const bindMinInput = document.querySelector('#cnt-bind-min')
  const bindMaxInput = document.querySelector('#cnt-bind-max')
  const bindKeywordInput = document.querySelector('#cnt-bind-keyword')
  const bindRewardInput = document.querySelector('#cnt-bind-reward')
  const bindStatus = document.querySelector('#cnt-bind-status')

  const logList = document.querySelector('#cnt-log-list')
  const logRefreshBtn = document.querySelector('#cnt-log-refresh')

  const audioList = document.querySelector('#cnt-audio-list')
  const audioForm = document.querySelector('#cnt-audio-form')
  const audioFileInput = document.querySelector('#cnt-audio-file')
  const audioStatus = document.querySelector('#cnt-audio-status')

  const themeZipForm = document.querySelector('#cnt-theme-zip-form')
  const themeSlugInput = document.querySelector('#cnt-theme-slug')
  const themeZipInput = document.querySelector('#cnt-theme-zip')
  const themeStatus = document.querySelector('#cnt-theme-status')
  const customThemesList = document.querySelector('#cnt-custom-themes')

  if (!form) return

  const kindLabels = {
    number: 'Число',
    uptime: 'Аптайм',
    countdown: 'Таймер',
    stopwatch: 'Секундомер',
    subathon: 'Сабатон'
  }
  const eventLabels = {
    donation: 'Донат',
    sub: 'Подписка',
    resub: 'Продление',
    gift_sub: 'Подарочные сабы',
    bits: 'Битсы',
    redemption: 'Награда за баллы',
    raid: 'Рейд',
    follow: 'Фоллоу'
  }

  let counters = []
  let presets = []
  let builtInSounds = []
  let audioFiles = []
  let themesList = []
  let selectedId = ''
  let editingId = ''

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function makeBtn(text, cls, onClick) {
    const b = document.createElement('button')
    b.type = 'button'
    if (cls) b.className = cls
    b.textContent = text
    b.addEventListener('click', onClick)
    return b
  }

  function formatNumber(v) {
    if (!Number.isFinite(v)) return '0'
    if (Math.abs(v - Math.round(v)) < 1e-6) return String(Math.round(v))
    return v.toFixed(2).replace(/0+$/, '').replace(/\.$/, '')
  }

  function formatDuration(sec) {
    const s = Math.max(0, Math.floor((Number(sec) || 0) + 0.001))
    const h = Math.floor(s / 3600)
    const m = Math.floor((s % 3600) / 60)
    const r = s % 60
    const pad = n => String(n).padStart(2, '0')
    return h > 0 ? `${pad(h)}:${pad(m)}:${pad(r)}` : `${pad(m)}:${pad(r)}`
  }

  function liveDisplay(snap) {
    const now = Date.now()
    if (snap.kind === 'number') {
      return `${snap.prefix || ''}${formatNumber(Number(snap.currentValue) || 0)}${snap.suffix || ''}`
    }
    if (snap.kind === 'uptime') return snap.displayValue || 'офлайн'
    if (snap.kind === 'stopwatch') {
      let elapsed = Number(snap.elapsedSeconds) || 0
      if (snap.running && snap.timerStartedAt) {
        const started = Date.parse(snap.timerStartedAt)
        if (!Number.isNaN(started)) elapsed += Math.max(0, (now - started) / 1000)
      }
      return `${snap.prefix || ''}${formatDuration(elapsed)}${snap.suffix || ''}`
    }
    if (snap.timerState === 'finished' && snap.zeroText) return snap.zeroText
    let rem = Number(snap.remainingSeconds) || 0
    if (snap.running && snap.timerTargetAt) {
      const target = Date.parse(snap.timerTargetAt)
      if (!Number.isNaN(target)) rem = Math.max(0, (target - now) / 1000)
    }
    return `${snap.prefix || ''}${formatDuration(rem)}${snap.suffix || ''}`
  }

  function currentCounter() {
    return counters.find(c => c.id === selectedId) || null
  }

  function renderSoundOptions() {
    const prev = zeroSoundSelect.value
    clearEl(zeroSoundSelect)
    for (const s of builtInSounds) {
      const opt = document.createElement('option')
      opt.value = s.id
      opt.textContent = s.label
      zeroSoundSelect.appendChild(opt)
    }
    for (const a of audioFiles) {
      const opt = document.createElement('option')
      opt.value = a.name
      opt.textContent = `Файл: ${a.name}`
      zeroSoundSelect.appendChild(opt)
    }
    if (prev && Array.from(zeroSoundSelect.options).some(o => o.value === prev)) {
      zeroSoundSelect.value = prev
    }
  }

  function renderThemeOptions() {
    const prev = themeSelect.value
    clearEl(themeSelect)
    for (const t of themesList) {
      const opt = document.createElement('option')
      opt.value = t.id
      opt.textContent = t.builtIn ? t.name : `${t.name} (своя)`
      themeSelect.appendChild(opt)
    }
    if (prev && Array.from(themeSelect.options).some(o => o.value === prev)) {
      themeSelect.value = prev
    }
    clearEl(customThemesList)
    const customs = themesList.filter(t => !t.builtIn)
    if (!customs.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Пользовательских тем пока нет.'
      customThemesList.appendChild(li)
      return
    }
    for (const t of customs) {
      const li = document.createElement('li')
      li.className = 'row'
      li.style.justifyContent = 'space-between'
      const span = document.createElement('span')
      span.textContent = `${t.name} (${t.id})`
      const del = makeBtn('Удалить', 'chip-btn', async () => {
        try {
          const resp = await fetch(`/counters/themes/${encodeURIComponent(t.id)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(await resp.text())
          themeStatus.textContent = `Тема «${t.name}» удалена.`
          await loadAll()
        } catch (err) {
          themeStatus.textContent = `Ошибка удаления темы: ${err.message || ''}`
        }
      })
      li.append(span, del)
      customThemesList.appendChild(li)
    }
  }

  function renderAudioList() {
    clearEl(audioList)
    if (!audioFiles.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Загруженных аудиофайлов нет.'
      audioList.appendChild(li)
      return
    }
    for (const f of audioFiles) {
      const li = document.createElement('li')
      li.className = 'row'
      li.style.justifyContent = 'space-between'
      const span = document.createElement('span')
      span.textContent = `${f.name} (${Math.max(1, Math.round(f.sizeBytes / 1024))} КБ)`
      const del = makeBtn('Удалить', 'chip-btn', async () => {
        try {
          const resp = await fetch(`/counters/audio/${encodeURIComponent(f.name)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(await resp.text())
          audioStatus.textContent = `Файл «${f.name}» удалён.`
          await loadAll()
        } catch (err) {
          audioStatus.textContent = `Ошибка удаления: ${err.message || ''}`
        }
      })
      li.append(span, del)
      audioList.appendChild(li)
    }
  }

  function renderPresets() {
    clearEl(presetBar)
    for (const p of presets) {
      const exists = counters.some(c => c.id === p.id)
      const btn = makeBtn(`+ ${p.name}`, 'chip-btn', async () => {
        btn.disabled = true
        try {
          const payload = { ...p }
          if (exists) delete payload.id
          const resp = await fetch('/counters', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload)
          })
          if (!resp.ok) throw new Error(await resp.text())
          const created = await resp.json()
          selectedId = created.id
          globalStatus.textContent = `Создан «${created.name}».`
          await loadAll()
        } catch (err) {
          globalStatus.textContent = `Не удалось создать: ${err.message || ''}`
        } finally {
          btn.disabled = false
        }
      })
      presetBar.appendChild(btn)
    }
  }

  async function adjustCounter(id, body) {
    try {
      const resp = await fetch(`/counters/${encodeURIComponent(id)}/adjust`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...body, source: 'dashboard' })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const snap = await resp.json()
      upsertCounter(snap)
      globalStatus.textContent = `${snap.name}: ${snap.displayValue}`
      if (selectedId === id) loadLog(id)
    } catch (err) {
      globalStatus.textContent = `Ошибка изменения: ${err.message || ''}`
    }
  }

  function upsertCounter(snap) {
    const idx = counters.findIndex(c => c.id === snap.id)
    if (idx >= 0) counters[idx] = snap
    else counters.push(snap)
    renderList()
    if (selectedId === snap.id) renderDetail(snap)
  }

  function resetForm() {
    editingId = ''
    formTitle.textContent = 'Создать счётчик или таймер'
    idInput.value = ''
    idInput.readOnly = false
    nameInput.value = ''
    kindSelect.value = 'number'
    cmdInput.value = ''
    roleSelect.value = 'moderator'
    prefixInput.value = ''
    suffixInput.value = ''
    initInput.value = '0'
    stepInput.value = '1'
    minInput.value = ''
    maxInput.value = ''
    onlyLiveBox.checked = false
    themeSelect.value = 'badge'
    accentInput.value = '#abf2d0'
    textColorInput.value = '#f2eff8'
    bgColorInput.value = '#14131a'
    zeroSoundSelect.value = 'chime'
    zeroTextInput.value = ''
    zeroChatInput.value = ''
    zeroSceneInput.value = ''
    saveBtn.textContent = 'Создать'
    cancelBtn.hidden = true
  }

  function fillForm(c) {
    editingId = c.id
    formTitle.textContent = `Редактирование: ${c.name}`
    idInput.value = c.id
    idInput.readOnly = true
    nameInput.value = c.name || ''
    kindSelect.value = c.kind || 'number'
    cmdInput.value = c.command || ''
    roleSelect.value = c.commandRole || 'moderator'
    prefixInput.value = c.prefix || ''
    suffixInput.value = c.suffix || ''
    initInput.value = String(c.initialValue ?? 0)
    stepInput.value = String(c.step ?? 1)
    minInput.value = c.minValue !== undefined && c.minValue !== null ? String(c.minValue) : ''
    maxInput.value = c.maxValue !== undefined && c.maxValue !== null ? String(c.maxValue) : ''
    onlyLiveBox.checked = Boolean(c.onlyWhenLive)
    themeSelect.value = c.theme || 'badge'
    accentInput.value = c.accentColor || '#abf2d0'
    textColorInput.value = c.textColor || '#f2eff8'
    bgColorInput.value = c.bgColor === 'transparent' ? '#14131a' : (c.bgColor || '#14131a')
    zeroSoundSelect.value = c.zeroSound || 'chime'
    zeroTextInput.value = c.zeroText || ''
    zeroChatInput.value = c.zeroChatMessage || ''
    zeroSceneInput.value = c.zeroObsScene || ''
    saveBtn.textContent = 'Сохранить изменения'
    cancelBtn.hidden = false
  }

  function renderList() {
    clearEl(listEl)
    if (!counters.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Счётчиков пока нет. Добавьте готовый шаблон выше.'
      listEl.appendChild(li)
      return
    }
    for (const snap of counters) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      if (snap.id === selectedId) {
        li.style.borderColor = '#abf2d0'
      }
      const head = document.createElement('div')
      head.className = 'row'
      head.style.justifyContent = 'space-between'

      const left = document.createElement('div')
      left.className = 'row'
      const title = document.createElement('strong')
      title.textContent = snap.name
      const badge = document.createElement('span')
      badge.className = 'don-badge'
      badge.textContent = kindLabels[snap.kind] || snap.kind
      left.append(title, badge)
      if (snap.command) {
        const cmd = document.createElement('span')
        cmd.className = 'meta'
        cmd.style.margin = '0'
        cmd.textContent = snap.command
        left.appendChild(cmd)
      }

      const val = document.createElement('strong')
      val.dataset.cntVal = snap.id
      val.style.fontVariantNumeric = 'tabular-nums'
      val.style.fontSize = '1.15rem'
      val.style.color = '#abf2d0'
      val.textContent = liveDisplay(snap)
      head.append(left, val)
      li.appendChild(head)

      const actions = document.createElement('div')
      actions.className = 'row'
      if (snap.kind === 'number') {
        actions.append(
          makeBtn('−', 'chip-btn', () => adjustCounter(snap.id, { action: 'decrement' })),
          makeBtn('+', 'chip-btn', () => adjustCounter(snap.id, { action: 'increment' })),
          makeBtn('↺ Сброс', 'chip-btn', () => adjustCounter(snap.id, { action: 'reset' }))
        )
      } else if (snap.kind !== 'uptime') {
        const playBtn = snap.timerState === 'running'
          ? makeBtn('⏸ Пауза', 'chip-btn', () => adjustCounter(snap.id, { action: 'pause' }))
          : makeBtn('▶ Старт', 'chip-btn', () => adjustCounter(snap.id, { action: 'start' }))
        actions.append(playBtn)
        if (snap.kind === 'countdown' || snap.kind === 'subathon') {
          actions.append(
            makeBtn('−1м', 'chip-btn', () => adjustCounter(snap.id, { action: 'add', delta: -60 })),
            makeBtn('+1м', 'chip-btn', () => adjustCounter(snap.id, { action: 'add', delta: 60 })),
            makeBtn('+5м', 'chip-btn', () => adjustCounter(snap.id, { action: 'add', delta: 300 }))
          )
        }
        actions.append(makeBtn('↺ Сброс', 'chip-btn', () => adjustCounter(snap.id, { action: 'reset' })))
      }
      actions.append(
        makeBtn('Открыть', 'chip-btn', () => selectCounter(snap.id)),
        makeBtn('Изменить', 'chip-btn', () => {
          selectCounter(snap.id)
          fillForm(snap)
          nameInput.focus()
        }),
        makeBtn('Удалить', 'chip-btn', async () => {
          try {
            const resp = await fetch(`/counters/${encodeURIComponent(snap.id)}`, { method: 'DELETE' })
            if (!resp.ok) throw new Error(await resp.text())
            globalStatus.textContent = `«${snap.name}» удалён.`
            counters = counters.filter(c => c.id !== snap.id)
            if (selectedId === snap.id) {
              selectedId = counters[0] ? counters[0].id : ''
            }
            if (editingId === snap.id) resetForm()
            renderList()
            const next = currentCounter()
            if (next) renderDetail(next)
            else previewSection.hidden = true
          } catch (err) {
            globalStatus.textContent = `Ошибка удаления: ${err.message || ''}`
          }
        })
      )
      li.appendChild(actions)
      listEl.appendChild(li)
    }
  }

  function renderDetail(snap) {
    if (!snap) {
      previewSection.hidden = true
      return
    }
    previewSection.hidden = false
    previewTitle.textContent = `Оверлей, привязки и журнал: ${snap.name}`
    const fullUrl = `${location.origin}${snap.overlayUrl || `/overlay/counter/${snap.id}`}`
    overlayUrlEl.textContent = fullUrl
    const wantSrc = `/overlay/counter/${encodeURIComponent(snap.id)}`
    if (previewFrame.getAttribute('src') !== wantSrc) {
      previewFrame.setAttribute('src', wantSrc)
    } else if (previewFrame.contentWindow) {
      try {
        previewFrame.contentWindow.postMessage({
          type: 'osd.sse',
          topic: 'counter.updated',
          data: JSON.stringify(snap)
        }, location.origin)
      } catch {
        // Ignore detached or cross-origin frames.
      }
    }

    clearEl(bindingList)
    const bindings = Array.isArray(snap.bindings) ? snap.bindings : []
    if (!bindings.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Автопривязок пока нет.'
      bindingList.appendChild(li)
    } else {
      for (const b of bindings) {
        const li = document.createElement('li')
        li.className = 'row'
        li.style.justifyContent = 'space-between'
        const desc = document.createElement('span')
        const evName = eventLabels[b.eventType] || b.eventType
        const modeTxt = b.mode === 'per_unit'
          ? `за каждые ${formatNumber(b.unitSize)} → ${b.delta >= 0 ? '+' : ''}${formatNumber(b.delta)} (остаток: ${formatNumber(b.remainder)})`
          : `за событие → ${b.delta >= 0 ? '+' : ''}${formatNumber(b.delta)}`
        const extra = []
        if (b.minAmount !== undefined && b.minAmount !== null) extra.push(`от ${b.minAmount}`)
        if (b.maxAmount !== undefined && b.maxAmount !== null) extra.push(`до ${b.maxAmount}`)
        if (b.keyword) extra.push(`слово «${b.keyword}»`)
        if (b.rewardMatch) extra.push(`награда «${b.rewardMatch}»`)
        desc.textContent = `${evName}: ${modeTxt}${extra.length ? ` · ${extra.join(', ')}` : ''}`

        const del = makeBtn('Удалить', 'chip-btn', async () => {
          try {
            const resp = await fetch(`/counters/${encodeURIComponent(snap.id)}/bindings/${encodeURIComponent(b.id)}`, { method: 'DELETE' })
            if (!resp.ok) throw new Error(await resp.text())
            bindStatus.textContent = 'Привязка удалена.'
            await loadAll()
          } catch (err) {
            bindStatus.textContent = `Ошибка: ${err.message || ''}`
          }
        })
        li.append(desc, del)
        bindingList.appendChild(li)
      }
    }
  }

  async function loadLog(id) {
    if (!id) return
    try {
      const resp = await fetch(`/counters/${encodeURIComponent(id)}/log?limit=25`, { cache: 'no-store' })
      if (!resp.ok) return
      const data = await resp.json()
      const entries = Array.isArray(data.entries) ? data.entries : []
      clearEl(logList)
      if (!entries.length) {
        const li = document.createElement('li')
        li.className = 'meta'
        li.textContent = 'Записей пока нет.'
        logList.appendChild(li)
        return
      }
      for (const e of entries) {
        const li = document.createElement('li')
        li.className = 'meta'
        li.style.margin = '0'
        const who = e.actor ? ` · ${e.actor}` : ''
        const note = e.note ? ` (${e.note})` : ''
        li.textContent = `${e.action}: ${formatNumber(e.oldValue)} → ${formatNumber(e.newValue)} (${e.delta >= 0 ? '+' : ''}${formatNumber(e.delta)}) [${e.source || 'system'}${who}]${note}`
        logList.appendChild(li)
      }
    } catch {
      // Ignore transient log errors.
    }
  }

  function selectCounter(id) {
    selectedId = id
    renderList()
    const snap = currentCounter()
    renderDetail(snap)
    if (snap) loadLog(snap.id)
  }

  async function loadAll() {
    try {
      const [cResp, tResp] = await Promise.all([
        fetch('/counters', { cache: 'no-store' }),
        fetch('/counters/themes', { cache: 'no-store' })
      ])
      if (cResp.ok) {
        const data = await cResp.json()
        counters = Array.isArray(data.counters) ? data.counters : []
        presets = Array.isArray(data.presets) ? data.presets : []
        builtInSounds = Array.isArray(data.sounds) ? data.sounds : []
        audioFiles = Array.isArray(data.audio) ? data.audio : []
      }
      if (tResp.ok) {
        const td = await tResp.json()
        themesList = Array.isArray(td.themes) ? td.themes : []
      }
      renderPresets()
      renderSoundOptions()
      renderThemeOptions()
      renderAudioList()
      if (!selectedId || !counters.some(c => c.id === selectedId)) {
        selectedId = counters[0] ? counters[0].id : ''
      }
      renderList()
      const snap = currentCounter()
      renderDetail(snap)
      if (snap) loadLog(snap.id)
    } catch {
      globalStatus.textContent = 'Не удалось загрузить счётчики.'
    }
  }

  form.addEventListener('submit', async event => {
    event.preventDefault()
    const payload = {
      name: nameInput.value.trim(),
      kind: kindSelect.value,
      command: cmdInput.value.trim(),
      commandRole: roleSelect.value,
      prefix: prefixInput.value,
      suffix: suffixInput.value,
      initialValue: Number(initInput.value || 0),
      step: Number(stepInput.value || 1),
      onlyWhenLive: onlyLiveBox.checked,
      theme: themeSelect.value || 'badge',
      accentColor: accentInput.value,
      textColor: textColorInput.value,
      bgColor: bgColorInput.value,
      zeroSound: zeroSoundSelect.value || 'chime',
      zeroText: zeroTextInput.value.trim(),
      zeroChatMessage: zeroChatInput.value.trim(),
      zeroObsScene: zeroSceneInput.value.trim()
    }
    if (!editingId && idInput.value.trim()) payload.id = idInput.value.trim()
    if (minInput.value.trim() !== '') payload.minValue = Number(minInput.value)
    else payload.clearMin = true
    if (maxInput.value.trim() !== '') payload.maxValue = Number(maxInput.value)
    else payload.clearMax = true

    try {
      const url = editingId ? `/counters/${encodeURIComponent(editingId)}` : '/counters'
      const method = editingId ? 'PUT' : 'POST'
      const resp = await fetch(url, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      selectedId = saved.id
      formStatus.textContent = editingId ? `«${saved.name}» сохранён.` : `«${saved.name}» создан.`
      resetForm()
      await loadAll()
    } catch (err) {
      formStatus.textContent = `Ошибка сохранения: ${err.message || ''}`
    }
  })

  cancelBtn.addEventListener('click', resetForm)

  bindForm.addEventListener('submit', async event => {
    event.preventDefault()
    if (!selectedId) return
    const payload = {
      eventType: bindEventSelect.value,
      mode: bindModeSelect.value,
      unitSize: Number(bindUnitInput.value || 1),
      delta: Number(bindDeltaInput.value || 1),
      keyword: bindKeywordInput.value.trim(),
      rewardMatch: bindRewardInput.value.trim()
    }
    if (bindMinInput.value.trim() !== '') payload.minAmount = Number(bindMinInput.value)
    if (bindMaxInput.value.trim() !== '') payload.maxAmount = Number(bindMaxInput.value)
    try {
      const resp = await fetch(`/counters/${encodeURIComponent(selectedId)}/bindings`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      bindStatus.textContent = 'Привязка добавлена.'
      bindKeywordInput.value = ''
      bindRewardInput.value = ''
      await loadAll()
    } catch (err) {
      bindStatus.textContent = `Ошибка привязки: ${err.message || ''}`
    }
  })

  copyUrlBtn.addEventListener('click', async () => {
    const snap = currentCounter()
    if (!snap) return
    const url = `${location.origin}${snap.overlayUrl}`
    try {
      await navigator.clipboard.writeText(url)
      detailStatus.textContent = 'Ссылка скопирована.'
    } catch {
      detailStatus.textContent = url
    }
  })

  addObsBtn.addEventListener('click', async () => {
    const snap = currentCounter()
    if (!snap) return
    try {
      const resp = await fetch('/obs/add-source', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sourceName: `OSD — ${snap.name}`,
          url: snap.overlayUrl,
          width: 480,
          height: 160,
          refresh: true
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const res = await resp.json()
      detailStatus.textContent = `Источник «${res.sourceName}» добавлен в OBS.`
    } catch (err) {
      detailStatus.textContent = `OBS недоступен: ${err.message || ''}`
    }
  })

  obsDockBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/obs/add-dock', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ preset: 'counters' })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const res = await resp.json()
      globalStatus.textContent = res.appliedToConfig
        ? `Док-панель «${res.title}» добавлена в global.ini. Перезапустите OBS.`
        : `${res.instructions} (${res.title}: ${res.url})`
    } catch (err) {
      globalStatus.textContent = `Ошибка добавления дока: ${err.message || ''}`
    }
  })

  testZeroBtn.addEventListener('click', async () => {
    if (!selectedId) return
    try {
      const resp = await fetch(`/counters/${encodeURIComponent(selectedId)}/test-zero`, { method: 'POST' })
      if (!resp.ok) throw new Error(await resp.text())
      detailStatus.textContent = 'Тест достижения нуля отправлен в оверлей, чат и OBS.'
    } catch (err) {
      detailStatus.textContent = `Ошибка теста: ${err.message || ''}`
    }
  })

  logRefreshBtn.addEventListener('click', () => loadLog(selectedId))

  audioForm.addEventListener('submit', async event => {
    event.preventDefault()
    if (!audioFileInput.files || !audioFileInput.files.length) return
    const fd = new FormData()
    fd.append('file', audioFileInput.files[0])
    try {
      const resp = await fetch('/counters/audio', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      audioStatus.textContent = `Загружен файл «${saved.name}».`
      audioFileInput.value = ''
      await loadAll()
    } catch (err) {
      audioStatus.textContent = `Ошибка загрузки: ${err.message || ''}`
    }
  })

  themeZipForm.addEventListener('submit', async event => {
    event.preventDefault()
    if (!themeZipInput.files || !themeZipInput.files.length) return
    const fd = new FormData()
    fd.append('slug', themeSlugInput.value.trim())
    fd.append('file', themeZipInput.files[0])
    try {
      const resp = await fetch('/counters/themes', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      themeStatus.textContent = `Тема «${saved.name}» загружена.`
      themeSlugInput.value = ''
      themeZipInput.value = ''
      await loadAll()
    } catch (err) {
      themeStatus.textContent = `Ошибка загрузки темы: ${err.message || ''}`
    }
  })

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail) return
    if (detail.topic === 'counter.updated') {
      try {
        const snap = JSON.parse(detail.data)
        upsertCounter(snap)
      } catch {
        // Ignore malformed payloads.
      }
    } else if (detail.topic === 'counter.deleted') {
      try {
        const d = JSON.parse(detail.data)
        counters = counters.filter(c => c.id !== d.id)
        if (selectedId === d.id) selectedId = counters[0] ? counters[0].id : ''
        renderList()
        renderDetail(currentCounter())
      } catch {
        // Ignore malformed payloads.
      }
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-counters') {
      loadAll()
    }
  })

  setInterval(() => {
    for (const snap of counters) {
      if (!snap.running || snap.kind === 'number') continue
      const el = listEl.querySelector(`[data-cnt-val="${CSS.escape(snap.id)}"]`)
      if (el) el.textContent = liveDisplay(snap)
    }
  }, 500)
})()
