import { lazy, Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { AuthProvider, useAuth } from './AuthContext';
import Layout from './components/Layout';
import Login from './pages/Login';
import Logout from './pages/Logout';
import ResetPin from './pages/ResetPin';
import ConfirmEmail from './pages/ConfirmEmail';
import Settings from './pages/Settings';
import Start from './pages/Start';

// The wall: its own small chunk, loaded by the screen on the wall only
const Wall = lazy(() => import('./pages/Wall'));

function Pages() {
    const { t } = useTranslation();
    const { person, loading, unreachable } = useAuth();
    if (unreachable) return <main><p role="status" className="px-4 py-10 text-center text-ink">{t('unreachable')}</p></main>;
    if (loading) return <main><p role="status" className="px-4 py-10 text-center text-muted">{t('common.loading')}</p></main>;
    if (!person) return <Login />;
    return (
        <Layout>
            <Routes>
                <Route path="/" element={<Start />} />
                <Route path="/settings" element={<Settings />} />
                <Route path="*" element={<Navigate to="/" replace />} />
            </Routes>
        </Layout>
    );
}

// Not logged in: the login screen at any address (it keeps ?next= for the app that sent the person here)
export default function App() {
    return (
        <BrowserRouter>
            <Routes>
                {/* The wall: no login, so outside the login and its checks (spec 2026-12-02 wall view) */}
                <Route path="/wall" element={<Suspense fallback={null}><Wall /></Suspense>} />
                <Route path="*" element={
                    <AuthProvider>
                        <Routes>
                            {/* Logged in or not: the apps' "Log out", and the link from the "Forgot PIN" mail */}
                            <Route path="/logout" element={<Logout />} />
                            <Route path="/reset-pin" element={<ResetPin />} />
                            <Route path="/confirm-email" element={<ConfirmEmail />} />
                            <Route path="*" element={<Pages />} />
                        </Routes>
                    </AuthProvider>
                } />
            </Routes>
        </BrowserRouter>
    );
}
