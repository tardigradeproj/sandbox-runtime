create table events (
    id         bigserial primary key,
    kind       text not null,
    object_id  text not null,
    type       text not null,
    message    text not null default '',
    created_at timestamptz not null default now()
);
