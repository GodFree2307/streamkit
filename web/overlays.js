(() => {
  const endStateBadge = document.querySelector('#ov-end-badge')
  const endStateText = document.querySelector('#ov-end-state-text')
  const endCumText = document.querySelector('#ov-end-cum')
  const endPreviewFrame = document.querySelector('#ov-end-preview')
  const endTestBtn = document.querySelector('#ov-end-test')
  const endCancelBtn = document.querySelector('#ov-end-cancel')
  const endResetCumBtn = document.querySelector('#ov-end-reset-cum')
  const endAddObsBtn = document.querySelector('#ov-end-add-obs')
  const endCopyUrlBtn = document.querySelector('#ov-end-copy-url')

  const endForm = document.querySelector('#ov-end-form')
  const endEnabled = document.querySelector('#ov-end-enabled')
  const endTriggerMode = document.querySelector('#ov-end-mode')
  const endSingleThresh = document.querySelector('#ov-end-single')
  const endCumThresh = document.querySelector('#ov-end-cum-thresh')
  const endCurrency = document.querySelector('#ov-end-currency')
  const endIncludeGifts = document.querySelector('#ov-end-gifts')
  const endCountdown = document.querySelector('#ov-end-countdown')
  const endFinalSec = document.querySelector('#ov-end-final-sec')
  const endTitle = document.querySelector('#ov-end-title')
  const endSubtitle = document.querySelector('#ov-end-subtitle')
  const endFinalText = document.querySelector('#ov-end-final-text')
  const endObsAction = document.querySelector('#ov-end-obs-action')
  const endObsScene = document.querySelector('#ov-end-obs-scene')
  const endSound = document.querySelector('#ov-end-sound')
  const endCancelCmd = document.querySelector('#ov-end-cancel-cmd')
  const endCancelRole = document.querySelector('#ov-end-cancel-role')
  const endChatTrigger = document.querySelector('#ov-end-chat-trigger')
  const endChatCancel = document.querySelector('#ov-end-chat-cancel')
  const endAccent = document.querySelector('#ov-end-accent')
  const endTextCol = document.querySelector('#ov-end-text-color')
  const endBgCol = document.querySelector('#ov-end-bg-color')
  const endStatus = document.querySelector('#ov-end-status')

  const raidPreviewFrame = document.querySelector('#ov-raid-preview')
  const raidForm = document.querySelector('#ov-raid-form')
  const raidEnabled = document.querySelector('#ov-raid-enabled')
  const raidMinViewers = document.querySelector('#ov-raid-min-viewers')
  const raidDuration = document.querySelector('#ov-raid-duration')
  const raidTitleTpl = document.querySelector('#ov-raid-title')
  const raidSubtitleTpl = document.querySelector('#ov-raid-subtitle')
  const raidAnim = document.querySelector('#ov-raid-anim')
  const raidSound = document.querySelector('#ov-raid-sound')
  const raidMediaSelect = document.querySelector('#ov-raid-media')
  const raidVolume = document.querySelector('#ov-raid-volume')
  const raidAccent = document.querySelector('#ov-raid-accent')
  const raidTextCol = document.querySelector('#ov-raid-text-color')
  const raidBgCol = document.querySelector('#ov-raid-bg-color')
  const raidTestUser = document.querySelector('#ov-raid-test-user')
  const raidTestViewers = document.querySelector('#ov-raid-test-viewers')
  const raidTestBtn = document.querySelector('#ov-raid-test')
  const raidAddObsBtn = document.querySelector('#ov-raid-add-obs')
  const raidCopyUrlBtn = document.querySelector('#ov-raid-copy-url')
  const raidStatus = document.querySelector('#ov-raid-status')

  const mediaForm = document.querySelector('#ov-media-form')
  const mediaFileInput = document.querySelector('#ov-media-file')
  const mediaList = document.querySelector('#ov-media-list')
  const mediaStatus = document.querySelector('#ov-media-status')

  if (!endForm || !raidForm) return

  let sounds = []
  let mediaFiles = []
  let currentEndState = null

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function populateSoundSelect(sel, prev) {
    clearEl(sel)
    for (const s of sounds) {
      const opt = document.createElement('option')
      opt.value = s.id
      opt.textContent = s.label
      sel.appendChild(opt)
    }
    for (const m of mediaFiles) {
      if (m.kind !== 'audio') continue
      const opt = document.createElement('option')
      opt.value = m.name
      opt.textContent = `Файл: ${m.name}`
      sel.appendChild(opt)
    }
    if (prev && Array.from(sel.options).some(o => o.value === prev)) {
      sel.value = prev
    }
  }

  function populateMediaSelect(prev) {
    clearEl(raidMediaSelect)
    const empty = document.createElement('option')
    empty.value = ''
    empty.textContent = 'Без картинки/видео'
    raidMediaSelect.appendChild(empty)
    for (const m of mediaFiles) {
      if (m.kind === 'audio') continue
      const opt = document.createElement('option')
      opt.value = m.name
      opt.textContent = `${m.kind === 'video' ? 'Видео' : 'Изображение'}: ${m.name}`
      raidMediaSelect.appendChild(opt)
    }
    if (prev && Array.from(raidMediaSelect.options).some(o => o.value === prev)) {
      raidMediaSelect.value = prev
    }
  }

  function renderMediaList() {
    clearEl(mediaList)
    if (!mediaFiles.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Файлов пока нет.'
      mediaList.appendChild(li)
      return
    }
    for (const m of mediaFiles) {
      const li = document.createElement('li')
      li.className = 'row'
      li.style.justifyContent = 'space-between'
      const label = document.createElement('span')
      label.textContent = `${m.name} (${m.kind}, ${Math.max(1, Math.round(m.sizeBytes / 1024))} КБ)`
      const del = document.createElement('button')
      del.type = 'button'
      del.className = 'chip-btn'
      del.textContent = 'Удалить'
      del.addEventListener('click', async () => {
        try {
          const resp = await fetch(`/overlays/media/${encodeURIComponent(m.name)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(await resp.text())
          mediaStatus.textContent = `Файл «${m.name}» удалён.`
          await loadAll()
        } catch (err) {
          mediaStatus.textContent = `Ошибка удаления: ${err.message || ''}`
        }
      })
      li.append(label, del)
      mediaList.appendChild(li)
    }
  }

  function postPreview(frame, topic, payload) {
    if (!frame || !frame.contentWindow) return
    try {
      frame.contentWindow.postMessage({
        type: 'osd.sse',
        topic,
        data: JSON.stringify(payload)
      }, location.origin)
    } catch {
      // Ignore detached frames.
    }
  }

  function applyEndState(st) {
    if (!st || typeof st !== 'object') return
    currentEndState = st
    const labels = {
      idle: { text: 'Ожидание', cls: '' },
      countdown: { text: 'Идёт отсчёт!', cls: 'is-err' },
      final: { text: 'Финальный экран', cls: 'is-warn' },
      executed: { text: 'Выполнено', cls: 'is-ok' },
      cancelled: { text: 'Отменено', cls: '' }
    }
    const info = labels[st.state] || labels.idle
    endStateBadge.className = info.cls ? `don-badge ${info.cls}` : 'don-badge'
    endStateBadge.textContent = info.text
    endCancelBtn.disabled = !st.active

    if (st.state === 'countdown') {
      const rem = Math.max(0, Math.ceil(Number(st.remainingSeconds) || 0))
      endStateText.textContent = `${st.title || 'Отсчёт'} · осталось ${rem} с (${st.donorName || '—'})`
    } else if (st.state === 'cancelled') {
      endStateText.textContent = `Отсчёт отменён (${st.cancelledBy || 'стример'}).`
    } else if (st.state === 'executed') {
      endStateText.textContent = `Действие OBS выполнено: ${st.executedAction || 'none'}${st.lastError ? ` (ошибка: ${st.lastError})` : ''}`
    } else {
      endStateText.textContent = 'Таймер завершения в режиме ожидания.'
    }
    endCumText.textContent = `Накоплено за стрим: ${Math.round((Number(st.cumulativeTotal) || 0) * 100) / 100} ${st.currency || 'RUB'}`
    postPreview(endPreviewFrame, 'overlay.endstream', st)
  }

  function fillEndForm(cfg) {
    if (!cfg) return
    endEnabled.checked = Boolean(cfg.enabled)
    endTriggerMode.value = cfg.triggerMode || 'single'
    endSingleThresh.value = String(cfg.singleThreshold ?? 5000)
    endCumThresh.value = String(cfg.cumulativeThreshold ?? 20000)
    endCurrency.value = cfg.currency || 'RUB'
    endIncludeGifts.checked = cfg.includeGifts !== false
    endCountdown.value = String(cfg.countdownSeconds ?? 60)
    endFinalSec.value = String(cfg.finalScreenSeconds ?? 6)
    endTitle.value = cfg.title || ''
    endSubtitle.value = cfg.subtitle || ''
    endFinalText.value = cfg.finalText || ''
    endObsAction.value = cfg.obsAction || 'switch_scene'
    endObsScene.value = cfg.obsScene || ''
    populateSoundSelect(endSound, cfg.sound || 'alarm')
    endCancelCmd.value = cfg.cancelCommand || ''
    endCancelRole.value = cfg.cancelRole || 'moderator'
    endChatTrigger.value = cfg.chatOnTrigger || ''
    endChatCancel.value = cfg.chatOnCancel || ''
    endAccent.value = cfg.accentColor || '#ff5e7e'
    endTextCol.value = cfg.textColor || '#f2eff8'
    endBgCol.value = cfg.bgColor || '#14131a'
  }

  function fillRaidForm(cfg) {
    if (!cfg) return
    raidEnabled.checked = cfg.enabled !== false
    raidMinViewers.value = String(cfg.minViewers ?? 1)
    raidDuration.value = String(cfg.durationSeconds ?? 10)
    raidTitleTpl.value = cfg.titleTemplate || ''
    raidSubtitleTpl.value = cfg.subtitleTemplate || ''
    raidAnim.value = cfg.animation || 'burst'
    populateSoundSelect(raidSound, cfg.sound || 'fanfare')
    populateMediaSelect(cfg.mediaFile || '')
    raidVolume.value = String(cfg.volume ?? 80)
    raidAccent.value = cfg.accentColor || '#abf2d0'
    raidTextCol.value = cfg.textColor || '#f2eff8'
    raidBgCol.value = cfg.bgColor || '#14131a'
  }

  async function loadAll() {
    try {
      const [eResp, rResp] = await Promise.all([
        fetch('/overlays/end-stream', { cache: 'no-store' }),
        fetch('/overlays/raid', { cache: 'no-store' })
      ])
      if (rResp.ok) {
        const rd = await rResp.json()
        sounds = Array.isArray(rd.sounds) ? rd.sounds : []
        mediaFiles = Array.isArray(rd.media) ? rd.media : []
        fillRaidForm(rd.settings)
        renderMediaList()
      }
      if (eResp.ok) {
        const ed = await eResp.json()
        if (!sounds.length && Array.isArray(ed.sounds)) sounds = ed.sounds
        fillEndForm(ed.settings)
        applyEndState(ed.state)
      }
    } catch {
      endStatus.textContent = 'Не удалось загрузить настройки спец-оверлеев.'
    }
  }

  endForm.addEventListener('submit', async event => {
    event.preventDefault()
    const payload = {
      enabled: endEnabled.checked,
      triggerMode: endTriggerMode.value,
      singleThreshold: Number(endSingleThresh.value || 0),
      cumulativeThreshold: Number(endCumThresh.value || 0),
      currency: endCurrency.value.trim() || 'RUB',
      includeGifts: endIncludeGifts.checked,
      countdownSeconds: Number(endCountdown.value || 60),
      finalScreenSeconds: Number(endFinalSec.value || 0),
      title: endTitle.value.trim(),
      subtitle: endSubtitle.value.trim(),
      finalText: endFinalText.value.trim(),
      obsAction: endObsAction.value,
      obsScene: endObsScene.value.trim(),
      sound: endSound.value || 'alarm',
      cancelCommand: endCancelCmd.value.trim(),
      cancelRole: endCancelRole.value,
      chatOnTrigger: endChatTrigger.value.trim(),
      chatOnCancel: endChatCancel.value.trim(),
      accentColor: endAccent.value,
      textColor: endTextCol.value,
      bgColor: endBgCol.value
    }
    try {
      const resp = await fetch('/overlays/end-stream', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      applyEndState(data.state)
      endStatus.textContent = 'Настройки завершения стрима сохранены.'
    } catch (err) {
      endStatus.textContent = `Ошибка сохранения: ${err.message || ''}`
    }
  })

  endTestBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/overlays/end-stream/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ countdownSeconds: 15, executeObs: false, donorName: 'Тестер', amount: 5000 })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      applyEndState(data.state)
      endStatus.textContent = 'Запущен тестовый отсчёт (15 с, без реальной остановки OBS).'
    } catch (err) {
      endStatus.textContent = `Ошибка теста: ${err.message || ''}`
    }
  })

  endCancelBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/overlays/end-stream/cancel', { method: 'POST' })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      applyEndState(data.state)
      endStatus.textContent = 'Отсчёт отменён.'
    } catch (err) {
      endStatus.textContent = `Ошибка отмены: ${err.message || ''}`
    }
  })

  endResetCumBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/overlays/end-stream/reset-cumulative', { method: 'POST' })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      applyEndState(data.state)
      endStatus.textContent = 'Накопительная сумма за стрим сброшена.'
    } catch (err) {
      endStatus.textContent = `Ошибка сброса: ${err.message || ''}`
    }
  })

  raidForm.addEventListener('submit', async event => {
    event.preventDefault()
    const payload = {
      enabled: raidEnabled.checked,
      minViewers: Number(raidMinViewers.value || 0),
      durationSeconds: Number(raidDuration.value || 10),
      titleTemplate: raidTitleTpl.value.trim(),
      subtitleTemplate: raidSubtitleTpl.value.trim(),
      animation: raidAnim.value,
      sound: raidSound.value || 'fanfare',
      mediaFile: raidMediaSelect.value || '',
      volume: Number(raidVolume.value || 80),
      accentColor: raidAccent.value,
      textColor: raidTextCol.value,
      bgColor: raidBgCol.value
    }
    try {
      const resp = await fetch('/overlays/raid', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      raidStatus.textContent = 'Настройки оверлея рейда сохранены.'
    } catch (err) {
      raidStatus.textContent = `Ошибка сохранения: ${err.message || ''}`
    }
  })

  raidTestBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/overlays/raid/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          user: raidTestUser.value.trim() || 'CoolRaider',
          viewers: Number(raidTestViewers.value || 42)
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      if (data.raid) postPreview(raidPreviewFrame, 'overlay.raid', data.raid)
      raidStatus.textContent = 'Тестовый рейд отправлен в оверлей.'
    } catch (err) {
      raidStatus.textContent = `Ошибка теста рейда: ${err.message || ''}`
    }
  })

  function wireObsAndCopy(addBtn, copyBtn, sourceName, path, statusEl) {
    copyBtn.addEventListener('click', async () => {
      const url = `${location.origin}${path}`
      try {
        await navigator.clipboard.writeText(url)
        statusEl.textContent = 'Ссылка скопирована.'
      } catch {
        statusEl.textContent = url
      }
    })
    addBtn.addEventListener('click', async () => {
      try {
        const resp = await fetch('/obs/add-source', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ sourceName, url: path, width: 1920, height: 1080, refresh: true })
        })
        if (!resp.ok) throw new Error(await resp.text())
        statusEl.textContent = `Источник «${sourceName}» добавлен в OBS (1920×1080).`
      } catch (err) {
        statusEl.textContent = `OBS недоступен: ${err.message || ''}`
      }
    })
  }

  wireObsAndCopy(endAddObsBtn, endCopyUrlBtn, 'OSD — Завершение стрима', '/overlay/end-stream', endStatus)
  wireObsAndCopy(raidAddObsBtn, raidCopyUrlBtn, 'OSD — Рейд', '/overlay/raid', raidStatus)

  for (const chip of document.querySelectorAll('[data-ov-insert]')) {
    chip.addEventListener('click', () => {
      const target = document.querySelector(chip.dataset.ovTarget)
      if (!target) return
      target.value = `${target.value}${chip.dataset.ovInsert}`
      target.focus()
    })
  }

  mediaForm.addEventListener('submit', async event => {
    event.preventDefault()
    if (!mediaFileInput.files || !mediaFileInput.files.length) return
    const fd = new FormData()
    fd.append('file', mediaFileInput.files[0])
    try {
      const resp = await fetch('/overlays/media', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      mediaStatus.textContent = `Загружен файл «${saved.name}».`
      mediaFileInput.value = ''
      await loadAll()
    } catch (err) {
      mediaStatus.textContent = `Ошибка загрузки: ${err.message || ''}`
    }
  })

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail) return
    try {
      if (detail.topic === 'overlay.endstream') applyEndState(JSON.parse(detail.data))
      else if (detail.topic === 'overlay.raid') postPreview(raidPreviewFrame, 'overlay.raid', JSON.parse(detail.data))
    } catch {
      // Ignore malformed payloads.
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-overlays') {
      loadAll()
    }
  })

  setInterval(() => {
    if (currentEndState && currentEndState.state === 'countdown' && currentEndState.countdownEndsAt) {
      const rem = Math.max(0, Math.ceil((Date.parse(currentEndState.countdownEndsAt) - Date.now()) / 1000))
      endStateText.textContent = `${currentEndState.title || 'Отсчёт'} · осталось ${rem} с (${currentEndState.donorName || '—'})`
    }
  }, 500)
})()
