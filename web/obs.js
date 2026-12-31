(() => {
  const statusBadge = document.querySelector('#obs-status-badge')
  const statusText = document.querySelector('#obs-status-text')
  const versionMeta = document.querySelector('#obs-version-meta')
  const sceneSelect = document.querySelector('#obs-scene-select')
  const sceneSwitchBtn = document.querySelector('#obs-scene-switch')
  const reconnectBtn = document.querySelector('#obs-reconnect')
  const disconnectBtn = document.querySelector('#obs-disconnect')
  const stopStreamBtn = document.querySelector('#obs-stop-stream')
  const controlStatus = document.querySelector('#obs-control-status')

  const widgetBaseMeta = document.querySelector('#obs-widget-base')
  const overlayGrid = document.querySelector('#obs-overlay-grid')
  const sourceSceneSelect = document.querySelector('#obs-source-scene')
  const helperSourceName = document.querySelector('#obs-helper-source')
  const helperShowBtn = document.querySelector('#obs-helper-show')
  const helperHideBtn = document.querySelector('#obs-helper-hide')
  const helperRefreshBtn = document.querySelector('#obs-helper-refresh')
  const sourceStatus = document.querySelector('#obs-source-status')

  const dockGrid = document.querySelector('#obs-dock-grid')
  const dockForm = document.querySelector('#obs-dock-form')
  const dockTitleInput = document.querySelector('#obs-dock-title')
  const dockUrlInput = document.querySelector('#obs-dock-url')
  const dockStatus = document.querySelector('#obs-dock-status')

  const profilesList = document.querySelector('#obs-profiles-list')
  const profileForm = document.querySelector('#obs-profile-form')
  const profIdInput = document.querySelector('#obs-prof-id')
  const profNameInput = document.querySelector('#obs-prof-name')
  const profHostInput = document.querySelector('#obs-prof-host')
  const profPortInput = document.querySelector('#obs-prof-port')
  const profPasswordInput = document.querySelector('#obs-prof-password')
  const profClearPwBtn = document.querySelector('#obs-prof-clear-pw')
  const profTlsBox = document.querySelector('#obs-prof-tls')
  const profWidgetUrlInput = document.querySelector('#obs-prof-widget-url')
  const profConfigDirInput = document.querySelector('#obs-prof-config-dir')
  const profPriorityInput = document.querySelector('#obs-prof-priority')
  const profEnabledBox = document.querySelector('#obs-prof-enabled')
  const profAutoBox = document.querySelector('#obs-prof-auto')
  const profSubmitBtn = document.querySelector('#obs-prof-submit')
  const profCancelBtn = document.querySelector('#obs-prof-cancel')
  const profStatus = document.querySelector('#obs-prof-status')
  const storageNote = document.querySelector('#obs-storage-note')

  if (!profileForm) return

  const stateLabels = {
    disconnected: { text: 'Отключён', cls: '' },
    connecting: { text: 'Подключение…', cls: 'is-warn' },
    reconnecting: { text: 'Переподключение…', cls: 'is-warn' },
    connected: { text: 'Подключён', cls: 'is-ok' },
    auth_error: { text: 'Неверный пароль', cls: 'is-err' },
    error: { text: 'Недоступен', cls: 'is-err' }
  }

  let profiles = []
  let overlayPresets = []
  let dockPresets = []
  let currentStatus = null
  let activeBaseUrl = 'http://127.0.0.1:8787'
  let editingId = ''
  let clearPwFlag = false
  let stopArmed = false
  let stopTimer = null

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function makeBadge(text, cls) {
    const span = document.createElement('span')
    span.className = cls ? `don-badge ${cls}` : 'don-badge'
    span.textContent = text
    return span
  }

  function resolveUrl(pathOrUrl) {
    if (!pathOrUrl) return activeBaseUrl
    if (pathOrUrl.startsWith('/')) return `${activeBaseUrl.replace(/\/$/, '')}${pathOrUrl}`
    return pathOrUrl
  }

  function renderScenes(selectEl, scenes, currentScene) {
    const prev = selectEl.value
    clearEl(selectEl)
    if (!Array.isArray(scenes) || !scenes.length) {
      const opt = document.createElement('option')
      opt.value = ''
      opt.textContent = 'Сцены появятся после подключения'
      selectEl.appendChild(opt)
      return
    }
    for (const sc of scenes) {
      const opt = document.createElement('option')
      opt.value = sc.name
      opt.textContent = sc.name
      selectEl.appendChild(opt)
    }
    if (currentScene && scenes.some(s => s.name === currentScene)) {
      selectEl.value = currentScene
    } else if (prev && scenes.some(s => s.name === prev)) {
      selectEl.value = prev
    }
  }

  function renderOverlayPresets() {
    clearEl(overlayGrid)
    for (const preset of overlayPresets) {
      const card = document.createElement('div')
      card.className = 'alerts-rule-card'
      const title = document.createElement('strong')
      title.textContent = preset.name
      const meta = document.createElement('span')
      meta.className = 'meta'
      meta.style.margin = '0'
      meta.textContent = `${preset.width}×${preset.height} · ${resolveUrl(preset.path)}`
      const btn = document.createElement('button')
      btn.type = 'button'
      btn.className = 'chip-btn'
      btn.textContent = `+ Добавить в OBS (${preset.width}×${preset.height})`
      btn.addEventListener('click', async () => {
        btn.disabled = true
        sourceStatus.textContent = `Добавляем «${preset.name}»…`
        try {
          const resp = await fetch('/obs/add-source', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              preset: preset.key,
              sceneName: sourceSceneSelect.value || '',
              refresh: true
            })
          })
          if (!resp.ok) throw new Error(await resp.text())
          const res = await resp.json()
          const action = res.created ? 'создан' : 'обновлён'
          sourceStatus.textContent = `Источник «${res.sourceName}» ${action} в сцене «${res.sceneName}» (${res.width}×${res.height}).`
        } catch (err) {
          sourceStatus.textContent = `Не удалось добавить источник: ${err.message || 'проверьте подключение OBS'}`
        } finally {
          btn.disabled = false
        }
      })
      card.append(title, meta, btn)
      overlayGrid.appendChild(card)
    }
  }

  function renderDockPresets() {
    clearEl(dockGrid)
    for (const dock of dockPresets.slice(0, 4)) {
      const btn = document.createElement('button')
      btn.type = 'button'
      btn.className = 'chip-btn'
      btn.textContent = `+ ${dock.title}`
      btn.addEventListener('click', async () => {
        btn.disabled = true
        try {
          const resp = await fetch('/obs/add-dock', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ preset: dock.key })
          })
          if (!resp.ok) throw new Error(await resp.text())
          const res = await resp.json()
          dockStatus.textContent = res.appliedToConfig
            ? `Док-панель «${res.title}» записана в global.ini. Перезапустите OBS.`
            : `${res.instructions} (${res.title}: ${res.url})`
        } catch (err) {
          dockStatus.textContent = `Ошибка добавления док-панели: ${err.message || ''}`
        } finally {
          btn.disabled = false
        }
      })
      dockGrid.appendChild(btn)
    }
  }

  function applyStatus(st) {
    if (!st || typeof st !== 'object') return
    currentStatus = st
    const prevBase = activeBaseUrl
    activeBaseUrl = st.widgetBaseUrl || 'http://127.0.0.1:8787'
    const info = stateLabels[st.state] || stateLabels.disconnected
    statusBadge.className = info.cls ? `don-badge ${info.cls}` : 'don-badge'
    statusBadge.textContent = info.text

    if (st.connected) {
      const streamText = st.streaming ? ' · в эфире' : ' · офлайн'
      statusText.textContent = `Подключён: ${st.activeProfileName || st.activeHost} (${st.activeHost}:${st.activePort})${streamText}.`
      versionMeta.textContent = `OBS ${st.obsVersion || '?'} · WebSocket ${st.wsVersion || '?'} (RPC v${st.rpcVersion || 1}) · Сцена: ${st.currentScene || '—'}`
    } else {
      statusText.textContent = st.lastError
        ? `OBS не подключён: ${st.lastError}`
        : 'OBS не подключён. Включите OBS WebSocket (порт 4455) или выберите профиль ниже.'
      versionMeta.textContent = st.reconnectCount ? `Попыток переподключения: ${st.reconnectCount}` : ''
    }

    if (storageNote) {
      storageNote.textContent = st.secretStorageReady
        ? 'Пароли OBS шифруются через Windows DPAPI.'
        : 'Вне Windows пароли OBS хранятся только в оперативной памяти (не записываются на диск).'
    }

    sceneSwitchBtn.disabled = !st.connected
    stopStreamBtn.disabled = !st.connected
    disconnectBtn.disabled = !st.connected
    widgetBaseMeta.textContent = `Текущий базовый адрес оверлеев: ${activeBaseUrl}`

    renderScenes(sceneSelect, st.scenes, st.currentScene)
    renderScenes(sourceSceneSelect, st.scenes, st.currentScene)
    if (prevBase !== activeBaseUrl) {
      renderOverlayPresets()
      window.dispatchEvent(new CustomEvent('osd:obs-host-changed', { detail: { baseUrl: activeBaseUrl } }))
    }
  }

  function resetProfileForm() {
    editingId = ''
    clearPwFlag = false
    profIdInput.value = ''
    profIdInput.readOnly = false
    profNameInput.value = ''
    profHostInput.value = '127.0.0.1'
    profPortInput.value = '4455'
    profPasswordInput.value = ''
    profTlsBox.checked = false
    profWidgetUrlInput.value = ''
    profConfigDirInput.value = ''
    profPriorityInput.value = '0'
    profEnabledBox.checked = true
    profAutoBox.checked = true
    profSubmitBtn.textContent = 'Добавить профиль'
    profCancelBtn.hidden = true
  }

  function fillProfileForm(p) {
    editingId = p.id
    clearPwFlag = false
    profIdInput.value = p.id
    profIdInput.readOnly = true
    profNameInput.value = p.name || ''
    profHostInput.value = p.host || '127.0.0.1'
    profPortInput.value = String(p.port || 4455)
    profPasswordInput.value = ''
    profTlsBox.checked = Boolean(p.useTls)
    profWidgetUrlInput.value = p.widgetBaseUrl || ''
    profConfigDirInput.value = p.obsConfigDir || ''
    profPriorityInput.value = String(p.priority || 0)
    profEnabledBox.checked = p.enabled !== false
    profAutoBox.checked = p.autoConnect !== false
    profSubmitBtn.textContent = 'Сохранить профиль'
    profCancelBtn.hidden = false
  }

  function renderProfiles() {
    clearEl(profilesList)
    if (!profiles.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Профилей пока нет.'
      profilesList.appendChild(li)
      return
    }
    for (const p of profiles) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const head = document.createElement('div')
      head.className = 'row'
      head.style.justifyContent = 'space-between'

      const left = document.createElement('div')
      left.className = 'row'
      const nameEl = document.createElement('strong')
      nameEl.textContent = p.name
      left.appendChild(nameEl)
      if (currentStatus && currentStatus.connected && currentStatus.activeProfileId === p.id) {
        left.appendChild(makeBadge('активен', 'is-ok'))
      }
      if (p.passwordConfigured) left.appendChild(makeBadge('пароль задан', ''))
      if (!p.enabled) left.appendChild(makeBadge('выключен', 'is-warn'))

      const addr = document.createElement('span')
      addr.className = 'meta'
      addr.style.margin = '0'
      addr.textContent = `${p.useTls ? 'wss' : 'ws'}://${p.host}:${p.port}`
      head.append(left, addr)
      li.appendChild(head)

      if (p.widgetBaseUrl) {
        const base = document.createElement('span')
        base.className = 'meta'
        base.style.margin = '0'
        base.textContent = `URL виджетов: ${p.widgetBaseUrl}`
        li.appendChild(base)
      }

      const actions = document.createElement('div')
      actions.className = 'row'
      const connectBtn = document.createElement('button')
      connectBtn.type = 'button'
      connectBtn.className = 'chip-btn'
      connectBtn.textContent = 'Подключить'
      connectBtn.addEventListener('click', async () => {
        connectBtn.disabled = true
        controlStatus.textContent = `Подключаемся к «${p.name}»…`
        try {
          const resp = await fetch('/obs/connect', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ profileId: p.id })
          })
          if (!resp.ok) throw new Error(await resp.text())
          applyStatus(await resp.json())
          renderProfiles()
          controlStatus.textContent = `Подключено к «${p.name}».`
        } catch (err) {
          controlStatus.textContent = `Не удалось подключиться: ${err.message || ''}`
          await loadAll()
        } finally {
          connectBtn.disabled = false
        }
      })

      const editBtn = document.createElement('button')
      editBtn.type = 'button'
      editBtn.className = 'chip-btn'
      editBtn.textContent = 'Изменить'
      editBtn.addEventListener('click', () => {
        fillProfileForm(p)
        profNameInput.focus()
      })

      const delBtn = document.createElement('button')
      delBtn.type = 'button'
      delBtn.className = 'button-danger'
      delBtn.textContent = 'Удалить'
      delBtn.disabled = p.id === 'local'
      delBtn.addEventListener('click', async () => {
        delBtn.disabled = true
        try {
          const resp = await fetch(`/obs/profiles/${encodeURIComponent(p.id)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(await resp.text())
          profStatus.textContent = `Профиль «${p.name}» удалён.`
          if (editingId === p.id) resetProfileForm()
          await loadAll()
        } catch (err) {
          profStatus.textContent = `Ошибка удаления: ${err.message || ''}`
          delBtn.disabled = false
        }
      })

      actions.append(connectBtn, editBtn, delBtn)
      li.appendChild(actions)
      profilesList.appendChild(li)
    }
  }

  async function loadAll() {
    try {
      const [stResp, prResp] = await Promise.all([
        fetch('/obs/status', { cache: 'no-store' }),
        fetch('/obs/profiles', { cache: 'no-store' })
      ])
      if (stResp.ok) {
        applyStatus(await stResp.json())
      }
      if (prResp.ok) {
        const data = await prResp.json()
        profiles = Array.isArray(data.profiles) ? data.profiles : []
        overlayPresets = Array.isArray(data.overlayPresets) ? data.overlayPresets : []
        dockPresets = Array.isArray(data.dockPresets) ? data.dockPresets : []
        if (data.widgetBaseUrl) activeBaseUrl = data.widgetBaseUrl
        renderOverlayPresets()
        renderDockPresets()
        renderProfiles()
      }
    } catch {
      controlStatus.textContent = 'Не удалось загрузить состояние OBS.'
    }
  }

  reconnectBtn.addEventListener('click', async () => {
    reconnectBtn.disabled = true
    try {
      const resp = await fetch('/obs/connect', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({})
      })
      if (!resp.ok) throw new Error(await resp.text())
      applyStatus(await resp.json())
      controlStatus.textContent = 'Подключение к OBS обновлено.'
    } catch (err) {
      controlStatus.textContent = `OBS недоступен: ${err.message || ''}`
    } finally {
      reconnectBtn.disabled = false
    }
  })

  disconnectBtn.addEventListener('click', async () => {
    const resp = await fetch('/obs/disconnect', { method: 'POST' })
    if (resp.ok) {
      applyStatus(await resp.json())
      controlStatus.textContent = 'Отключено от OBS.'
      renderProfiles()
    }
  })

  sceneSwitchBtn.addEventListener('click', async () => {
    const sceneName = sceneSelect.value
    if (!sceneName) return
    try {
      const resp = await fetch('/obs/scene', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sceneName })
      })
      if (!resp.ok) throw new Error(await resp.text())
      applyStatus(await resp.json())
      controlStatus.textContent = `Сцена переключена на «${sceneName}».`
    } catch (err) {
      controlStatus.textContent = `Ошибка переключения: ${err.message || ''}`
    }
  })

  stopStreamBtn.addEventListener('click', async () => {
    if (!stopArmed) {
      stopArmed = true
      stopStreamBtn.classList.add('is-confirm')
      stopStreamBtn.textContent = 'Точно остановить?'
      stopTimer = setTimeout(() => {
        stopArmed = false
        stopStreamBtn.classList.remove('is-confirm')
        stopStreamBtn.textContent = 'Остановить стрим'
      }, 5000)
      return
    }
    stopArmed = false
    clearTimeout(stopTimer)
    stopStreamBtn.classList.remove('is-confirm')
    stopStreamBtn.textContent = 'Остановить стрим'
    try {
      const resp = await fetch('/obs/stop-stream', { method: 'POST' })
      if (!resp.ok) throw new Error(await resp.text())
      applyStatus(await resp.json())
      controlStatus.textContent = 'Команда остановки стрима отправлена.'
    } catch (err) {
      controlStatus.textContent = `Ошибка остановки: ${err.message || ''}`
    }
  })

  async function sendVisibility(visible) {
    const sourceName = helperSourceName.value.trim()
    if (!sourceName) {
      sourceStatus.textContent = 'Укажите название источника.'
      return
    }
    try {
      const resp = await fetch('/obs/source/visibility', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sceneName: sourceSceneSelect.value || '', sourceName, visible })
      })
      if (!resp.ok) throw new Error(await resp.text())
      sourceStatus.textContent = visible ? `Источник «${sourceName}» показан.` : `Источник «${sourceName}» скрыт.`
    } catch (err) {
      sourceStatus.textContent = `Ошибка видимости: ${err.message || ''}`
    }
  }
  helperShowBtn.addEventListener('click', () => sendVisibility(true))
  helperHideBtn.addEventListener('click', () => sendVisibility(false))
  helperRefreshBtn.addEventListener('click', async () => {
    const sourceName = helperSourceName.value.trim()
    if (!sourceName) {
      sourceStatus.textContent = 'Укажите название источника.'
      return
    }
    try {
      const resp = await fetch('/obs/source/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sourceName })
      })
      if (!resp.ok) throw new Error(await resp.text())
      sourceStatus.textContent = `Источник «${sourceName}» перезагружен.`
    } catch (err) {
      sourceStatus.textContent = `Ошибка перезагрузки: ${err.message || ''}`
    }
  })

  dockForm.addEventListener('submit', async event => {
    event.preventDefault()
    try {
      const resp = await fetch('/obs/add-dock', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          title: dockTitleInput.value.trim(),
          url: dockUrlInput.value.trim()
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const res = await resp.json()
      dockStatus.textContent = res.appliedToConfig
        ? `Док-панель «${res.title}» добавлена в global.ini. Перезапустите OBS.`
        : `${res.instructions} (${res.title}: ${res.url})`
      dockTitleInput.value = ''
      dockUrlInput.value = ''
    } catch (err) {
      dockStatus.textContent = `Ошибка: ${err.message || 'проверьте поля'}`
    }
  })

  profClearPwBtn.addEventListener('click', () => {
    clearPwFlag = true
    profPasswordInput.value = ''
    profStatus.textContent = 'Пароль будет очищен при сохранении профиля.'
  })
  profCancelBtn.addEventListener('click', resetProfileForm)

  profileForm.addEventListener('submit', async event => {
    event.preventDefault()
    const payload = {
      name: profNameInput.value.trim(),
      host: profHostInput.value.trim(),
      port: Number(profPortInput.value || 4455),
      useTls: profTlsBox.checked,
      widgetBaseUrl: profWidgetUrlInput.value.trim(),
      obsConfigDir: profConfigDirInput.value.trim(),
      priority: Number(profPriorityInput.value || 0),
      enabled: profEnabledBox.checked,
      autoConnect: profAutoBox.checked,
      clearPassword: clearPwFlag
    }
    if (profPasswordInput.value.trim()) {
      payload.password = profPasswordInput.value.trim()
    }
    if (!editingId && profIdInput.value.trim()) {
      payload.id = profIdInput.value.trim()
    }
    try {
      const url = editingId ? `/obs/profiles/${encodeURIComponent(editingId)}` : '/obs/profiles'
      const method = editingId ? 'PUT' : 'POST'
      const resp = await fetch(url, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      profStatus.textContent = editingId ? `Профиль «${saved.name}» обновлён.` : `Профиль «${saved.name}» создан.`
      resetProfileForm()
      await loadAll()
    } catch (err) {
      profStatus.textContent = `Ошибка сохранения профиля: ${err.message || ''}`
    }
  })

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail || detail.topic !== 'obs.status') return
    try {
      applyStatus(JSON.parse(detail.data))
      renderProfiles()
    } catch {
      // Ignore malformed payloads.
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-obs') {
      loadAll()
    }
  })
})()
