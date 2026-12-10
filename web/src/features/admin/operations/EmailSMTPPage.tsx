import React, { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { Mail } from 'lucide-react';
import { api, ApiError } from '../../../api/client';

export function EmailSMTPPage() {
  const { data } = useQuery({
    queryKey: ['smtp'],
    queryFn: ({ signal }) => api.getSMTP(signal),
  });
  const [host, setHost] = useState('');
  const [port, setPort] = useState('587');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [from, setFrom] = useState('artifact-registry@localhost');
  const [tlsMode, setTlsMode] = useState('starttls');
  const [testTo, setTestTo] = useState('');
  const [msg, setMsg] = useState('');
  const syncedRef = useRef(false);

  useEffect(() => {
    if (data && !syncedRef.current) {
      syncedRef.current = true;
      setHost(data.host || '');
      setPort(String(data.port || 587));
      setUsername(data.username || '');
      setFrom(data.from_address || '');
      setTlsMode(data.tls_mode || 'starttls');
    }
  }, [data]);

  const saveMut = useMutation({
    mutationFn: () => api.saveSMTP({ enabled: Boolean(host), host, port: Number(port) || 587, username, password: password || undefined, from_address: from, tls_mode: tlsMode }),
    onSuccess: () => { setPassword(''); setMsg('Настройки SMTP сохранены.'); },
  });
  const testMut = useMutation({
    mutationFn: () => api.testSMTP(testTo),
    onSuccess: () => setMsg('Тестовое письмо отправлено!'),
    onError: (e) => setMsg('Ошибка SMTP: ' + (e instanceof ApiError ? e.message : '')),
  });

  return (
    <div className="max-w-3xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2"><Mail className="w-5 h-5 text-[var(--ar-primary)]" /><span>Почта (SMTP)</span></h1>
      <form onSubmit={(e) => { e.preventDefault(); saveMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {msg && <div className="p-2.5 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm">{msg}</div>}
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          <input value={host} onChange={(e) => setHost(e.target.value)} placeholder="SMTP Host" className="md:col-span-2 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input type="number" value={port} onChange={(e) => setPort(e.target.value)} placeholder="Port" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="Логин" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Пароль (AES-256-GCM)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <select value={tlsMode} onChange={(e) => setTlsMode(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="starttls">STARTTLS</option><option value="tls">Implicit TLS</option><option value="none">Без TLS</option>
          </select>
        </div>
        <input value={from} onChange={(e) => setFrom(e.target.value)} placeholder="From Address" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        <div className="flex flex-wrap gap-2">
          <button type="submit" className="px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">Сохранить SMTP</button>
          <input value={testTo} onChange={(e) => setTestTo(e.target.value)} placeholder="admin@example.com" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <button type="button" onClick={() => testMut.mutate()} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm cursor-pointer">Отправить тест</button>
        </div>
      </form>
    </div>
  );
}
