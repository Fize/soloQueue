import { useEffect, useState } from 'react'
import { toast } from 'sonner'

import { getSpeechConfig, getSpeechStatus, installSpeech, updateSpeechConfig } from '@/lib/api'
import { useTranslation } from '@/lib/i18n'
import type { SpeechConfig, SpeechStatus } from '@/types'
import { SpeechSection } from './SpeechSection'

/** Self-contained speech-to-text settings: owns its own load/save/install state. */
export function SpeechPanel() {
  const { t } = useTranslation()
  const [speech, setSpeech] = useState<SpeechConfig>({ enabled: false, model: 'small', modelDir: '' })
  const [speechStatus, setSpeechStatus] = useState<SpeechStatus | null>(null)
  const [installing, setInstalling] = useState(false)
  const [installError, setInstallError] = useState<string | null>(null)

  const INSTALL_KEY = 'soloqueue_speech_installing'

  // Restore installing state after tab navigation — if the user navigated
  // away while install was running, resume polling the status endpoint.
  useEffect(() => {
    if (sessionStorage.getItem(INSTALL_KEY) !== 'true') return
    // Restore the persisted installation state before starting polling.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setInstalling(true)

    const start = Date.now()
    const maxWait = 2 * 60 * 1000 // 2 minutes

    const poll = setInterval(async () => {
      try {
        const st = await getSpeechStatus()
        if (st.ready) {
          sessionStorage.removeItem(INSTALL_KEY)
          setInstalling(false)
          setSpeechStatus(st)
          toast.success(t('config.speechInstalled'))
          clearInterval(poll)
          return
        }
        if (Date.now() - start > maxWait) {
          sessionStorage.removeItem(INSTALL_KEY)
          setInstalling(false)
          setInstallError(t('config.speechInstallTimeout'))
          toast.error(t('config.speechInstallTimeout'))
          clearInterval(poll)
        }
      } catch {
        // status endpoint temporarily unavailable, keep polling
      }
    }, 3000)

    return () => clearInterval(poll)
  }, [t])

  useEffect(() => {
    let cancelled = false
    Promise.all([getSpeechConfig(), getSpeechStatus().catch(() => null)])
      .then(([cfg, st]) => {
        if (cancelled) return
        if (cfg) setSpeech(cfg)
        setSpeechStatus(st)
      })
      .catch((error) => { if (!cancelled) toast.error((error as Error).message) })
    return () => { cancelled = true }
  }, [])

  const saveSpeech = async () => {
    try {
      setSpeech(await updateSpeechConfig(speech))
      toast.success(t('config.speechSave'))
    } catch (error) {
      toast.error((error as Error).message)
    }
  }

  const handleInstallSpeech = async () => {
    setInstalling(true)
    setInstallError(null)
    sessionStorage.setItem(INSTALL_KEY, 'true')
    try {
      const result = await installSpeech(speech.model || 'small')
      if (result.success) {
        sessionStorage.removeItem(INSTALL_KEY)
        toast.success(t('config.speechInstalled'))
        const status = await getSpeechStatus()
        setSpeechStatus(status)
        setInstalling(false)
      } else {
        sessionStorage.removeItem(INSTALL_KEY)
        setInstallError(result.detail || result.error || t('config.speechInstallFailed'))
        toast.error(result.error || t('config.speechInstallFailed'))
        setInstalling(false)
      }
    } catch (error) {
      sessionStorage.removeItem(INSTALL_KEY)
      const msg = (error as Error).message
      setInstallError(msg)
      setInstalling(false)
      toast.error(msg)
    }
  }

  return (
    <SpeechSection config={speech} onChange={setSpeech} onSave={saveSpeech} status={speechStatus} onInstall={handleInstallSpeech} installing={installing} installError={installError} onDismissError={() => setInstallError(null)} />
  )
}
