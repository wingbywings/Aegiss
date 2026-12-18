CREATE TABLE public.credential_redaction_marks (
    project_id bigint NOT NULL REFERENCES public.projects(id),
    byte_length integer NOT NULL CHECK (byte_length BETWEEN 1 AND 98304),
    key_tag bytea NOT NULL CHECK (octet_length(key_tag)=32),
    prefix_mac bytea NOT NULL CHECK (octet_length(prefix_mac)=32),
    exact_mac bytea NOT NULL CHECK (octet_length(exact_mac)=32),
    PRIMARY KEY (project_id,byte_length,prefix_mac,exact_mac)
);
