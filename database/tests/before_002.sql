INSERT INTO public.users (email, password_hash, role, created_at)
VALUES ('before@example.test', '!', 'user', '2026-01-01 00:00:00+00');
INSERT INTO public.wallets (user_id)
SELECT id FROM public.users WHERE email = 'before@example.test';
