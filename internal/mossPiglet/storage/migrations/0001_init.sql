create table node (
    id            text primary key,
    data          jsonb not null,
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now(),
    state_version bigint not null default 1
);

create table sandbox (
    id            text primary key,
    data          jsonb not null,
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now(),
    state_version bigint not null default 1
);

create table checkpoint (
    id            text primary key,
    data          jsonb not null,
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now(),
    state_version bigint not null default 1
);

create table events (
    id         bigserial primary key,
    kind       text not null,
    object_id  text not null,
    type       text not null,
    message    text not null default '',
    created_at timestamptz not null default now()
);
