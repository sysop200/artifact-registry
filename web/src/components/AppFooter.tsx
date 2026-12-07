import { useEffect, useState } from 'react';
import { Check, Copy, Mail, Scale, X } from 'lucide-react';
import { EPL2_TEXT_EN, EPL2_TEXT_RU } from './epl2License';

interface AppFooterProps {
  variant?: 'layout' | 'auth';
}

const DEVELOPER_EMAIL = 'sysop200@cisec.ru';

/**
 * Общий футер приложения с интерактивным просмотром лицензии EPL-2.0
 * и раскрытием контактного e-mail разработчика по клику.
 */
export function AppFooter({ variant = 'layout' }: AppFooterProps) {
  const [licenseOpen, setLicenseOpen] = useState(false);
  const [licenseLang, setLicenseLang] = useState<'ru' | 'en'>('ru');
  const [emailVisible, setEmailVisible] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!licenseOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setLicenseOpen(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [licenseOpen]);

  const handleCopyEmail = async () => {
    try {
      await navigator.clipboard.writeText(DEVELOPER_EMAIL);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // Игнорируем ошибку, если буфер обмена недоступен (например, на незащищённом HTTP)
    }
  };

  const licenseTrigger = (
    <span>
      Лицензионная политика:{' '}
      <button
        type="button"
        onClick={() => setLicenseOpen(true)}
        className="text-[var(--ar-primary)] hover:underline font-medium cursor-pointer"
      >
        &laquo;Eclipse Public License - v 2.0&raquo;
      </button>
    </span>
  );

  const developerBlock = (
    <span className="inline-flex flex-wrap items-center justify-center gap-x-2 gap-y-1">
      <span>
        Разработка проекта:{' '}
        <button
          type="button"
          aria-expanded={emailVisible}
          onClick={() => setEmailVisible((v) => !v)}
          className="text-[var(--ar-primary)] hover:underline font-medium cursor-pointer"
        >
          Нехорошев М.В.
        </button>
      </span>
      {emailVisible && (
        <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-[var(--ar-text)]">
          <Mail className="w-3.5 h-3.5 text-[var(--ar-primary)] shrink-0" />
          <span>e-mail:</span>
          <a
            href={`mailto:${DEVELOPER_EMAIL}`}
            className="text-[var(--ar-primary)] hover:underline font-medium"
          >
            {DEVELOPER_EMAIL}
          </a>
          <button
            type="button"
            onClick={handleCopyEmail}
            title="Скопировать e-mail"
            className="p-0.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-text-muted)] hover:text-[var(--ar-text)] cursor-pointer"
          >
            {copied ? <Check className="w-3.5 h-3.5 text-[var(--ar-success)]" /> : <Copy className="w-3.5 h-3.5" />}
          </button>
        </span>
      )}
    </span>
  );

  return (
    <>
      {variant === 'auth' ? (
        <footer className="mt-6 text-center text-xs text-[var(--ar-text-muted)] space-y-1.5">
          <div>{licenseTrigger}</div>
          <div>{developerBlock}</div>
        </footer>
      ) : (
        <footer className="border-t border-[var(--ar-border)] bg-[var(--ar-surface)]/80 px-6 py-3 text-xs text-[var(--ar-text-muted)] flex flex-wrap items-center justify-between gap-x-6 gap-y-1.5">
          {licenseTrigger}
          {developerBlock}
        </footer>
      )}

      {licenseOpen && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="epl2-modal-title"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 backdrop-blur-[1px] p-4"
          onClick={(e) => {
            if (e.target === e.currentTarget) {
              setLicenseOpen(false);
            }
          }}
        >
          <div className="w-full max-w-3xl rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] text-[var(--ar-text)] shadow-2xl flex flex-col max-h-[85vh] overflow-hidden">
            {/* Шапка модального окна */}
            <div className="flex items-center justify-between gap-3 px-5 py-4 border-b border-[var(--ar-border)] bg-[var(--ar-surface-alt)]/60">
              <div className="flex items-center gap-2.5 min-w-0">
                <Scale className="w-5 h-5 text-[var(--ar-primary)] shrink-0" />
                <div className="min-w-0">
                  <h2 id="epl2-modal-title" className="text-base font-semibold truncate">
                    Eclipse Public License — v 2.0 (EPL-2.0)
                  </h2>
                  <p className="text-xs text-[var(--ar-text-muted)]">
                    Лицензионная политика программного обеспечения Artifact Registry
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => setLicenseOpen(false)}
                aria-label="Закрыть окно лицензии"
                className="p-1.5 rounded-lg text-[var(--ar-text-muted)] hover:text-[var(--ar-text)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {/* Переключатель языка текста лицензии */}
            <div className="flex items-center gap-2 px-5 py-2.5 border-b border-[var(--ar-border)] bg-[var(--ar-surface)]">
              <button
                type="button"
                onClick={() => setLicenseLang('ru')}
                className={`px-3 py-1 rounded-md text-xs font-medium transition-colors cursor-pointer ${
                  licenseLang === 'ru'
                    ? 'bg-[var(--ar-primary)] text-white'
                    : 'bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] hover:bg-[var(--ar-hover)]'
                }`}
              >
                Русский (справочный)
              </button>
              <button
                type="button"
                onClick={() => setLicenseLang('en')}
                className={`px-3 py-1 rounded-md text-xs font-medium transition-colors cursor-pointer ${
                  licenseLang === 'en'
                    ? 'bg-[var(--ar-primary)] text-white'
                    : 'bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] hover:bg-[var(--ar-hover)]'
                }`}
              >
                English (официальный текст)
              </button>
            </div>

            {/* Прокручиваемый текст лицензии */}
            <div className="flex-1 overflow-y-auto p-5 bg-[var(--ar-bg)]">
              <pre className="whitespace-pre-wrap font-sans text-xs leading-relaxed text-[var(--ar-text)] m-0">
                {licenseLang === 'ru' ? EPL2_TEXT_RU : EPL2_TEXT_EN}
              </pre>
            </div>

            {/* Нижняя панель с кнопкой "Прочитал" */}
            <div className="flex items-center justify-between gap-4 px-5 py-3.5 border-t border-[var(--ar-border)] bg-[var(--ar-surface)]">
              <span className="text-xs text-[var(--ar-text-muted)] font-mono">
                SPDX-License-Identifier: EPL-2.0
              </span>
              <button
                type="button"
                onClick={() => setLicenseOpen(false)}
                className="px-5 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white font-semibold text-sm transition-colors cursor-pointer"
              >
                Прочитал
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
