-- +goose Up
SET LOCAL ROLE vps_owner;
ALTER TABLE public.users ADD COLUMN display_name text;
UPDATE public.users SET display_name = split_part(email, '@', 1);
ALTER TABLE public.users ALTER COLUMN display_name SET DEFAULT '',
                         ALTER COLUMN display_name SET NOT NULL;

RESET ROLE;

-- +goose Down
SET LOCAL ROLE vps_owner;
ALTER TABLE public.users DROP COLUMN display_name;
RESET ROLE;
