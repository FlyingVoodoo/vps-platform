DO $$
BEGIN
    IF NOT EXISTS (
        SELECT FROM public.users u JOIN public.wallets w ON w.user_id = u.id
        WHERE u.email = 'before@example.test' AND u.password_hash = '!' AND u.role = 'user'
          AND u.created_at = '2026-01-01 00:00:00+00' AND u.disabled_at IS NULL
          AND w.balance_minor = 0 AND u.display_name = 'before'
    ) THEN
        RAISE EXCEPTION '002: потеря данных или ошибка backfill';
    END IF;
END;
$$;
