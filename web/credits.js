(() => {
  const previewFrame = document.querySelector('#cr-preview-frame')
  const playBtn = document.querySelector('#cr-play')
  const stopBtn = document.querySelector('#cr-stop')
  const refreshBtn = document.querySelector('#cr-refresh')
  const addObsBtn = document.querySelector('#cr-add-obs')
  const copyUrlBtn = document.querySelector('#cr-copy-url')
  const statsEl = document.querySelector('#cr-stats')
  const statusEl = document.querySelector('#cr-status')
  const exportStatus = document.querySelector('#cr-export-status')

  const form = document.querySelector('#cr-form')
  const windowSel = document.querySelector('#cr-window')
  const headerInput = document.querySelector('#cr-header')
  const subtitleInput = document.querySelector('#cr-subtitle')
  const footerInput = document.querySelector('#cr-footer')
  const playbackSel = document.querySelector('#cr-playback')
  const scrollModeSel = document.querySelector('#cr-scroll-mode')
  const durationInput = document.querySelector('#cr-duration')
  const speedInput = document.querySelector('#cr-speed')
  const pageSecInput = document.querySelector('#cr-page-sec')
  const colsInput = document.querySelector('#cr-cols')
  const fontSel = document.querySelector('#cr-font')
  const accentInput = document.querySelector('#cr-accent')
  const textColInput = document.querySelector('#cr-text-color')
  const bgColInput = document.querySelector('#cr-bg-color')
  const bgMediaSel = document.querySelector('#cr-bg-media')
  const bgDimInput = document.querySelector('#cr-bg-dim')
  const musicMediaSel = document.querySelector('#cr-music-media')
  const musicVolInput = document.querySelector('#cr-music-vol')
  const excludeBotsBox = document.querySelector('#cr-exclude-bots')
  const excludedInput = document.querySelector('#cr-excluded')
  const triggerCmdInput = document.querySelector('#cr-trigger-cmd')
  const triggerRoleSel = document.querySelector('#cr-trigger-role')
  const triggerSceneInput = document.querySelector('#cr-trigger-scene')
  const triggerSourceBox = document.querySelector('#cr-trigger-source')

  const sectionsList = document.querySelector('#cr-sections-list')
  const customList = document.querySelector('#cr-custom-list')
  const customAddForm = document.querySelector('#cr-custom-form')
  const customTitleInput = document.querySelector('#cr-custom-title')
  const customItemsInput = document.querySelector('#cr-custom-items')

  const mediaForm = document.querySelector('#cr-media-form')
  const mediaFileInput = document.querySelector('#cr-media-file')
  const mediaList = document.querySelector('#cr-media-list')
  const mediaStatus = document.querySelector('#cr-media-status')

  if (!form) return

  let settings = null
  let sections = []
  let customSections = []
  let mediaFiles = []

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function postPreview(topic, payload) {
    if (!previewFrame || !previewFrame.contentWindow) return
    try {
      previewFrame.contentWindow.postMessage({
        type: 'osd.sse',
        topic,
        data: JSON.stringify(payload)
      }, location.origin)
    } catch {
      // Ignore detached frames.
    }
  }

  function populateMediaSelects(bgPrev, musicPrev) {
    clearEl(bgMediaSel)
    const noBg = document.createElement('option')
    noBg.value = ''
    noBg.textContent = 'Без фона (градиент)'
    bgMediaSel.appendChild(noBg)

    clearEl(musicMediaSel)
    const noMusic = document.createElement('option')
    noMusic.value = ''
    noMusic.textContent = 'Без музыки'
    musicMediaSel.appendChild(noMusic)

    for (const m of mediaFiles) {
      const opt = document.createElement('option')
      opt.value = m.name
      if (m.kind === 'audio') {
        opt.textContent = m.name
        musicMediaSel.appendChild(opt)
      } else {
        opt.textContent = `${m.kind === 'video' ? 'Видео' : 'Фото'}: ${m.name}`
        bgMediaSel.appendChild(opt)
      }
    }
    if (bgPrev && Array.from(bgMediaSel.options).some(o => o.value === bgPrev)) bgMediaSel.value = bgPrev
    if (musicPrev && Array.from(musicMediaSel.options).some(o => o.value === musicPrev)) musicMediaSel.value = musicPrev
  }

  function renderMediaList() {
    clearEl(mediaList)
    if (!mediaFiles.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Загруженных файлов нет.'
      mediaList.appendChild(li)
      return
    }
    for (const m of mediaFiles) {
      const li = document.createElement('li')
      li.className = 'row'
      li.style.justifyContent = 'space-between'
      const span = document.createElement('span')
      span.textContent = `${m.name} (${m.kind}, ${Math.max(1, Math.round(m.sizeBytes / 1024))} КБ)`
      const del = document.createElement('button')
      del.type = 'button'
      del.className = 'chip-btn'
      del.textContent = 'Удалить'
      del.addEventListener('click', async () => {
        try {
          const resp = await fetch(`/credits/media/${encodeURIComponent(m.name)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(await resp.text())
          mediaStatus.textContent = `Файл «${m.name}» удалён.`
          await loadAll()
        } catch (err) {
          mediaStatus.textContent = `Ошибка: ${err.message || ''}`
        }
      })
      li.append(span, del)
      mediaList.appendChild(li)
    }
  }

  function renderSectionsEditor() {
    clearEl(sectionsList)
    for (const sec of sections) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const row = document.createElement('div')
      row.className = 'row'

      const toggleLabel = document.createElement('label')
      toggleLabel.className = 'checkbox-row'
      const cb = document.createElement('input')
      cb.type = 'checkbox'
      cb.checked = sec.enabled !== false
      cb.addEventListener('change', () => { sec.enabled = cb.checked })
      toggleLabel.append(cb, document.createTextNode(sec.id))

      const titleIn = document.createElement('input')
      titleIn.type = 'text'
      titleIn.maxLength = 80
      titleIn.value = sec.title || ''
      titleIn.setAttribute('aria-label', `Название секции ${sec.id}`)
      titleIn.addEventListener('input', () => { sec.title = titleIn.value })

      const limitIn = document.createElement('input')
      limitIn.type = 'number'
      limitIn.min = '1'
      limitIn.max = '200'
      limitIn.style.flex = '0 0 84px'
      limitIn.value = String(sec.limit || 25)
      limitIn.setAttribute('aria-label', `Лимит ${sec.id}`)
      limitIn.addEventListener('input', () => { sec.limit = Number(limitIn.value || 25) })

      const sortSel = document.createElement('select')
      sortSel.style.flex = '0 0 140px'
      for (const [val, label] of [['metric', 'По сумме/акт.'], ['name', 'По имени'], ['recent', 'Сначала новые']]) {
        const opt = document.createElement('option')
        opt.value = val
        opt.textContent = label
        sortSel.appendChild(opt)
      }
      sortSel.value = sec.sortBy || 'metric'
      sortSel.addEventListener('change', () => { sec.sortBy = sortSel.value })

      const orderIn = document.createElement('input')
      orderIn.type = 'number'
      orderIn.min = '0'
      orderIn.max = '99'
      orderIn.style.flex = '0 0 70px'
      orderIn.value = String(sec.order ?? 0)
      orderIn.setAttribute('aria-label', `Порядок ${sec.id}`)
      orderIn.addEventListener('input', () => { sec.order = Number(orderIn.value || 0) })

      row.append(toggleLabel, titleIn, limitIn, sortSel, orderIn)
      li.appendChild(row)
      sectionsList.appendChild(li)
    }
  }

  function renderCustomSections() {
    clearEl(customList)
    if (!customSections.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Своих секций пока нет.'
      customList.appendChild(li)
      return
    }
    customSections.forEach((cs, idx) => {
      const li = document.createElement('li')
      li.className = 'row'
      li.style.justifyContent = 'space-between'
      const text = document.createElement('span')
      text.textContent = `${cs.title}: ${(cs.items || []).join(', ')}`
      const del = document.createElement('button')
      del.type = 'button'
      del.className = 'chip-btn'
      del.textContent = 'Удалить'
      del.addEventListener('click', () => {
        customSections.splice(idx, 1)
        renderCustomSections()
      })
      li.append(text, del)
      customList.appendChild(li)
    })
  }

  function fillForm(cfg) {
    settings = cfg
    sections = Array.isArray(cfg.sections) ? cfg.sections.map(s => ({ ...s })) : []
    customSections = Array.isArray(cfg.customSections) ? cfg.customSections.map(s => ({ ...s, items: [...(s.items || [])] })) : []

    windowSel.value = cfg.window || 'stream'
    headerInput.value = cfg.headerTitle || ''
    subtitleInput.value = cfg.subtitle || ''
    footerInput.value = cfg.footerText || ''
    playbackSel.value = cfg.playbackMode || 'scroll'
    scrollModeSel.value = cfg.scrollMode || 'duration'
    durationInput.value = String(cfg.durationSeconds ?? 45)
    speedInput.value = String(cfg.speedPxPerSec ?? 60)
    pageSecInput.value = String(cfg.pageSeconds ?? 6)
    colsInput.value = String(cfg.columns ?? 2)
    fontSel.value = cfg.fontFamily || 'system'
    accentInput.value = cfg.accentColor || '#abf2d0'
    textColInput.value = cfg.textColor || '#f2eff8'
    bgColInput.value = cfg.bgColor || '#14131a'
    bgDimInput.value = String(cfg.bgDim ?? 55)
    musicVolInput.value = String(cfg.musicVolume ?? 50)
    excludeBotsBox.checked = cfg.excludeBots !== false
    excludedInput.value = (cfg.excludedUsers || []).join(', ')
    triggerCmdInput.value = cfg.triggerCommand || ''
    triggerRoleSel.value = cfg.triggerRole || 'moderator'
    triggerSceneInput.value = cfg.triggerObsScene || ''
    triggerSourceBox.checked = cfg.triggerOnSourceActive !== false
    populateMediaSelects(cfg.bgMedia || '', cfg.musicMedia || '')
    renderSectionsEditor()
    renderCustomSections()
  }

  function collectSettings() {
    return {
      window: windowSel.value,
      headerTitle: headerInput.value.trim(),
      subtitle: subtitleInput.value.trim(),
      footerText: footerInput.value.trim(),
      playbackMode: playbackSel.value,
      scrollMode: scrollModeSel.value,
      durationSeconds: Number(durationInput.value || 45),
      speedPxPerSec: Number(speedInput.value || 60),
      pageSeconds: Number(pageSecInput.value || 6),
      columns: Number(colsInput.value || 2),
      fontFamily: fontSel.value,
      accentColor: accentInput.value,
      textColor: textColInput.value,
      bgColor: bgColInput.value,
      bgMedia: bgMediaSel.value || '',
      bgDim: Number(bgDimInput.value || 55),
      musicMedia: musicMediaSel.value || '',
      musicVolume: Number(musicVolInput.value || 50),
      excludeBots: excludeBotsBox.checked,
      excludedUsers: excludedInput.value.split(',').map(s => s.trim()).filter(Boolean),
      triggerCommand: triggerCmdInput.value.trim(),
      triggerRole: triggerRoleSel.value,
      triggerObsScene: triggerSceneInput.value.trim(),
      triggerOnSourceActive: triggerSourceBox.checked,
      sections,
      customSections
    }
  }

  async function refreshStats() {
    try {
      const resp = await fetch(`/credits/data?window=${encodeURIComponent(windowSel.value || 'stream')}`, { cache: 'no-store' })
      if (!resp.ok) return
      const data = await resp.json()
      const st = data.stats || {}
      const countSecs = (data.sections || []).length
      statsEl.textContent = `Секций с данными: ${countSecs} · Донатов: ${st.totalDonated || 0} ₽ (${st.donorCount || 0} чел.) · Подписок: ${st.subCount || 0} · Фолловеров: ${st.followerCount || 0} · Рейдов: ${st.raidCount || 0} · Сообщений: ${st.messageCount || 0}`
    } catch {
      // Ignore stats fetch error.
    }
  }

  async function loadAll() {
    try {
      const resp = await fetch('/credits/settings', { cache: 'no-store' })
      if (resp.ok) {
        const d = await resp.json()
        mediaFiles = Array.isArray(d.media) ? d.media : []
        fillForm(d.settings)
        renderMediaList()
      }
      await refreshStats()
    } catch {
      statusEl.textContent = 'Не удалось загрузить настройки титров.'
    }
  }

  form.addEventListener('submit', async event => {
    event.preventDefault()
    try {
      const resp = await fetch('/credits/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(collectSettings())
      })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      fillForm(data.settings)
      statusEl.textContent = 'Настройки титров сохранены.'
      await refreshStats()
    } catch (err) {
      statusEl.textContent = `Ошибка сохранения: ${err.message || ''}`
    }
  })

  customAddForm.addEventListener('submit', event => {
    event.preventDefault()
    const title = customTitleInput.value.trim()
    const items = customItemsInput.value.split('\n').map(s => s.trim()).filter(Boolean)
    if (!title || !items.length) return
    customSections.push({
      id: `custom-${Date.now()}`,
      title,
      items,
      enabled: true,
      order: 50 + customSections.length
    })
    customTitleInput.value = ''
    customItemsInput.value = ''
    renderCustomSections()
    statusEl.textContent = `Секция «${title}» добавлена — нажмите «Сохранить настройки».`
  })

  playBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch(`/credits/play?window=${encodeURIComponent(windowSel.value || 'stream')}`, { method: 'POST' })
      if (!resp.ok) throw new Error(await resp.text())
      const ev = await resp.json()
      postPreview('credits.play', ev)
      statusEl.textContent = 'Титры запущены в предпросмотре и OBS.'
    } catch (err) {
      statusEl.textContent = `Ошибка запуска: ${err.message || ''}`
    }
  })

  stopBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/credits/stop', { method: 'POST' })
      if (!resp.ok) throw new Error(await resp.text())
      postPreview('credits.stop', {})
      statusEl.textContent = 'Титры остановлены.'
    } catch (err) {
      statusEl.textContent = `Ошибка остановки: ${err.message || ''}`
    }
  })

  refreshBtn.addEventListener('click', refreshStats)

  copyUrlBtn.addEventListener('click', async () => {
    const url = `${location.origin}/overlay/credits`
    try {
      await navigator.clipboard.writeText(url)
      statusEl.textContent = 'Ссылка скопирована.'
    } catch {
      statusEl.textContent = url
    }
  })

  addObsBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/obs/add-source', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sourceName: 'OSD — Титры',
          url: '/overlay/credits',
          width: 1920,
          height: 1080,
          refresh: true
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      statusEl.textContent = 'Источник «OSD — Титры» добавлен в OBS (1920×1080).'
    } catch (err) {
      statusEl.textContent = `OBS недоступен: ${err.message || ''}`
    }
  })

  for (const btn of document.querySelectorAll('[data-cr-export]')) {
    btn.addEventListener('click', async () => {
      const ratio = btn.dataset.crExport
      btn.disabled = true
      exportStatus.textContent = `Готовим PNG ${ratio}…`
      try {
        const resp = await fetch('/credits/export', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ ratio, window: windowSel.value || 'stream' })
        })
        if (!resp.ok) throw new Error(await resp.text())
        const blob = await resp.blob()
        const url = URL.createObjectURL(blob)
        const a = document.createElement('a')
        a.href = url
        a.download = `stream-recap-${ratio.replace(':', 'x')}.png`
        document.body.appendChild(a)
        a.click()
        a.remove()
        setTimeout(() => URL.revokeObjectURL(url), 3000)
        exportStatus.textContent = `PNG ${ratio} (${Math.max(1, Math.round(blob.size / 1024))} КБ) готов к скачиванию.`
      } catch (err) {
        exportStatus.textContent = `Ошибка экспорта: ${err.message || ''}`
      } finally {
        btn.disabled = false
      }
    })
  }

  mediaForm.addEventListener('submit', async event => {
    event.preventDefault()
    if (!mediaFileInput.files || !mediaFileInput.files.length) return
    const fd = new FormData()
    fd.append('file', mediaFileInput.files[0])
    try {
      const resp = await fetch('/credits/media', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      mediaStatus.textContent = `Файл «${saved.name}» загружен.`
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
      if (detail.topic === 'credits.play') postPreview('credits.play', JSON.parse(detail.data))
      else if (detail.topic === 'credits.stop') postPreview('credits.stop', {})
    } catch {
      // Ignore malformed payloads.
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-credits') {
      loadAll()
    }
  })
})()
