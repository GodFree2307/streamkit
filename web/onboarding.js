(() => {
  const wizard = document.querySelector('#onboarding-wizard')
  const wizardCloseBtn = document.querySelector('#wizard-dismiss')
  const wizardReopenBtn = document.querySelector('#wizard-reopen')
  const sidebarWizardBtn = document.querySelector('#sidebar-wizard-btn')
  const wizardTwitchStatus = document.querySelector('#wizard-twitch-status')
  const wizardTwitchBtn = document.querySelector('#wizard-twitch-btn')
  const wizardCopyBtn = document.querySelector('#wizard-copy-btn')
  const wizardCopyStatus = document.querySelector('#wizard-copy-status')
  const wizardDemoBtn = document.querySelector('#wizard-demo-btn')
  const wizardDemoStatus = document.querySelector('#wizard-demo-status')

  const sidebarModeToggle = document.querySelector('#sidebar-mode-toggle')
  const advancedToggle = document.querySelector('#ui-advanced-toggle')
  const uiModeStatus = document.querySelector('#ui-mode-status')

  const updateBanner = document.querySelector('#update-banner')
  const updateBannerText = document.querySelector('#update-banner-text')
  const updateBannerLink = document.querySelector('#update-banner-link')
  const appVersionText = document.querySelector('#app-version-text')

  const autostartToggle = document.querySelector('#tray-autostart-toggle')
  const autostartNote = document.querySelector('#tray-autostart-note')
  const autostartStatus = document.querySelector('#tray-autostart-status')

  let state = { completed: false, advancedMode: false }

  function applyState() {
    document.body.classList.toggle('is-advanced', Boolean(state.advancedMode))
    if (advancedToggle) advancedToggle.checked = Boolean(state.advancedMode)
    if (sidebarModeToggle) {
      sidebarModeToggle.textContent = state.advancedMode ? 'Режим: Расширенный' : 'Режим: Простой'
    }
    if (wizard) wizard.hidden = Boolean(state.completed)
  }

  async function saveOnboarding(patch, statusEl, msg) {
    try {
      const response = await fetch('/settings/onboarding', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch)
      })
      if (!response.ok) throw new Error(response.status)
      state = await response.json()
      applyState()
      if (statusEl && msg) statusEl.textContent = msg
    } catch {
      if (statusEl) statusEl.textContent = 'Не удалось сохранить настройки интерфейса.'
    }
  }

  async function loadOnboarding() {
    try {
      const response = await fetch('/settings/onboarding', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      state = await response.json()
      applyState()
    } catch {
      applyState()
    }
  }

  function openTab(tabId) {
    const tab = document.querySelector(`#${tabId}`)
    if (tab) tab.click()
  }

  if (wizardCloseBtn) {
    wizardCloseBtn.addEventListener('click', () => {
      saveOnboarding({ completed: true }, uiModeStatus, '')
    })
  }

  if (wizardReopenBtn) {
    wizardReopenBtn.addEventListener('click', () => {
      saveOnboarding({ completed: false }, uiModeStatus, 'Мастер первого запуска открыт на вкладке «Главная и чат».')
      openTab('tab-overview')
      if (wizard) wizard.scrollIntoView({ behavior: 'smooth', block: 'start' })
    })
  }

  if (sidebarWizardBtn) {
    sidebarWizardBtn.addEventListener('click', () => {
      saveOnboarding({ completed: false }, uiModeStatus, '')
      openTab('tab-overview')
    })
  }

  if (wizardTwitchBtn) {
    wizardTwitchBtn.addEventListener('click', () => {
      openTab('tab-overview')
      const section = document.querySelector('#twitch-title')
      if (section) section.scrollIntoView({ behavior: 'smooth', block: 'start' })
    })
  }

  if (wizardCopyBtn) {
    wizardCopyBtn.addEventListener('click', async () => {
      const url = new URL('/overlay/chat/default', location.href).href
      try {
        await navigator.clipboard.writeText(url)
        wizardCopyStatus.textContent = 'Ссылка скопирована! Вставьте её в OBS → Источники → Браузер (400×720).'
      } catch {
        const input = document.querySelector('#overlay-url')
        if (input) {
          input.focus()
          input.select()
        }
        wizardCopyStatus.textContent = 'Скопируйте выделенную ссылку ниже (Ctrl+C).'
      }
    })
  }

  if (wizardDemoBtn) {
    wizardDemoBtn.addEventListener('click', async () => {
      wizardDemoBtn.disabled = true
      wizardDemoStatus.textContent = ''
      try {
        const response = await fetch('/demo', { method: 'POST' })
        if (!response.ok) throw new Error(response.status)
        wizardDemoStatus.textContent = 'Готово! Тестовое сообщение отправлено в предпросмотр и OBS.'
        window.dispatchEvent(new CustomEvent('osd:chat-changed'))
      } catch {
        wizardDemoStatus.textContent = 'Не удалось отправить тестовое сообщение.'
      } finally {
        wizardDemoBtn.disabled = false
      }
    })
  }

  window.addEventListener('osd:twitch-status', event => {
    const data = event.detail
    if (!wizardTwitchStatus || !data) return
    if (data.session && data.login) {
      wizardTwitchStatus.textContent = `Подключён канал @${data.login}`
    } else if (data.hasDefaultClient) {
      wizardTwitchStatus.textContent = 'Не подключён — достаточно нажать «Войти через Twitch».'
    } else {
      wizardTwitchStatus.textContent = 'Не подключён — укажите Client ID в разделе Twitch ниже.'
    }
  })

  if (advancedToggle) {
    advancedToggle.addEventListener('change', () => {
      saveOnboarding(
        { advancedMode: advancedToggle.checked },
        uiModeStatus,
        advancedToggle.checked ? 'Включён расширенный режим.' : 'Включён простой режим.'
      )
    })
  }

  if (sidebarModeToggle) {
    sidebarModeToggle.addEventListener('click', () => {
      saveOnboarding(
        { advancedMode: !state.advancedMode },
        uiModeStatus,
        !state.advancedMode ? 'Включён расширенный режим.' : 'Включён простой режим.'
      )
    })
  }

  // Human-friendly fade preset chips on chat screen form.
  const fadeInput = document.querySelector('#screen-fade-seconds')
  for (const btn of document.querySelectorAll('[data-fade-preset]')) {
    btn.addEventListener('click', () => {
      if (!fadeInput) return
      fadeInput.value = btn.dataset.fadePreset
      fadeInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }

  async function loadAppInfo() {
    try {
      const response = await fetch('/app/info', { cache: 'no-store' })
      if (!response.ok) return
      const data = await response.json()
      if (appVersionText) {
        appVersionText.textContent = `Версия: ${data.version || 'dev'}`
      }
      if (
        updateBanner &&
        data.updateAvailable &&
        typeof data.latestUrl === 'string' &&
        data.latestUrl.startsWith('https://github.com/')
      ) {
        updateBannerText.textContent = `Доступна новая версия ${data.latestVersion || ''}`
        updateBannerLink.href = data.latestUrl
        updateBanner.hidden = false
      }
    } catch {
      // Offline mode stays silent.
    }
  }

  async function loadTrayStatus() {
    if (!autostartToggle) return
    try {
      const response = await fetch('/app/tray', { cache: 'no-store' })
      if (!response.ok) return
      const data = await response.json()
      autostartToggle.checked = Boolean(data.autostartEnabled)
      autostartToggle.disabled = !data.supported
      if (autostartNote) {
        autostartNote.textContent = data.supported
          ? 'Запускать Open Stream Dashboard автоматически при входе в Windows.'
          : 'Иконка в трее и автозапуск доступны только в сборке для Windows.'
      }
    } catch {
      autostartToggle.disabled = true
    }
  }

  if (autostartToggle) {
    autostartToggle.addEventListener('change', async () => {
      autostartStatus.textContent = ''
      try {
        const response = await fetch('/app/tray', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ autostartEnabled: autostartToggle.checked })
        })
        if (!response.ok) throw new Error(response.status)
        const data = await response.json()
        autostartToggle.checked = Boolean(data.autostartEnabled)
        autostartStatus.textContent = data.autostartEnabled ? 'Автозапуск включён.' : 'Автозапуск выключен.'
      } catch {
        autostartToggle.checked = !autostartToggle.checked
        autostartStatus.textContent = 'Не удалось изменить автозапуск.'
      }
    })
  }

  loadOnboarding()
  loadAppInfo()
  loadTrayStatus()
})()
