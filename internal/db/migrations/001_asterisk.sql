
CREATE TABLE musiconhold (
    name character varying(80) NOT NULL,
    mode character varying(60),
    directory character varying(255),
    application character varying(255),
    digit character varying(1),
    sort character varying(10),
    format character varying(10),
    stamp timestamp without time zone,
    loop_last character varying(60)
);

CREATE TABLE musiconhold_entry (
    name character varying(80) NOT NULL,
    "position" integer NOT NULL,
    entry character varying(1024) NOT NULL
);

CREATE TABLE ps_aors (
    id character varying(255) NOT NULL,
    contact character varying(255),
    default_expiration integer,
    mailboxes character varying(80),
    max_contacts integer,
    minimum_expiration integer,
    remove_existing character varying(60),
    qualify_frequency integer,
    authenticate_qualify character varying(60),
    maximum_expiration integer,
    outbound_proxy character varying(255),
    support_path character varying(60),
    qualify_timeout double precision,
    voicemail_extension character varying(40),
    remove_unavailable character varying(60),
    qualify_2xx_only character varying(60)
);

CREATE TABLE ps_auths (
    id character varying(255) NOT NULL,
    auth_type character varying(60),
    nonce_lifetime integer,
    md5_cred character varying(40),
    password character varying(80),
    realm character varying(255),
    username character varying(40),
    refresh_token character varying(255),
    oauth_clientid character varying(255),
    oauth_secret character varying(255),
    password_digest character varying(1024),
    supported_algorithms_uas character varying(1024),
    supported_algorithms_uac character varying(1024)
);

CREATE TABLE ps_contacts (
    id character varying(255) NOT NULL,
    uri character varying(511),
    expiration_time bigint,
    qualify_frequency integer,
    outbound_proxy character varying(255),
    path text,
    user_agent character varying(255),
    qualify_timeout double precision,
    reg_server character varying(255),
    authenticate_qualify character varying(60),
    via_addr character varying(40),
    via_port integer,
    call_id character varying(255),
    endpoint character varying(255),
    prune_on_boot character varying(60),
    qualify_2xx_only character varying(60)
);

CREATE TABLE ps_domain_aliases (
    id character varying(255) NOT NULL,
    domain character varying(255)
);

CREATE TABLE ps_endpoint_id_ips (
    id character varying(255) NOT NULL,
    endpoint character varying(255),
    match character varying(80),
    srv_lookups character varying(60),
    match_header character varying(255),
    match_request_uri character varying(255)
);

CREATE TABLE ps_endpoints (
    id character varying(255) NOT NULL,
    transport character varying(40),
    aors character varying(2048),
    auth character varying(255),
    context character varying(40),
    disallow character varying(200),
    allow character varying(200),
    direct_media character varying(60),
    connected_line_method character varying(60),
    direct_media_method character varying(60),
    direct_media_glare_mitigation character varying(60),
    disable_direct_media_on_nat character varying(60),
    dtmf_mode character varying(60),
    external_media_address character varying(40),
    force_rport character varying(60),
    ice_support character varying(60),
    identify_by character varying(80),
    mailboxes character varying(40),
    moh_suggest character varying(40),
    outbound_auth character varying(255),
    outbound_proxy character varying(255),
    rewrite_contact character varying(60),
    rtp_ipv6 character varying(60),
    rtp_symmetric character varying(60),
    send_diversion character varying(60),
    send_pai character varying(60),
    send_rpid character varying(60),
    timers_min_se integer,
    timers character varying(60),
    timers_sess_expires integer,
    callerid character varying(40),
    callerid_privacy character varying(60),
    callerid_tag character varying(40),
    "100rel" character varying(60),
    aggregate_mwi character varying(60),
    trust_id_inbound character varying(60),
    trust_id_outbound character varying(60),
    use_ptime character varying(60),
    use_avpf character varying(60),
    media_encryption character varying(60),
    inband_progress character varying(60),
    call_group character varying(40),
    pickup_group character varying(40),
    named_call_group character varying(40),
    named_pickup_group character varying(40),
    device_state_busy_at integer,
    fax_detect character varying(60),
    t38_udptl character varying(60),
    t38_udptl_ec character varying(60),
    t38_udptl_maxdatagram integer,
    t38_udptl_nat character varying(60),
    t38_udptl_ipv6 character varying(60),
    tone_zone character varying(40),
    language character varying(40),
    one_touch_recording character varying(60),
    record_on_feature character varying(40),
    record_off_feature character varying(40),
    rtp_engine character varying(40),
    allow_transfer character varying(60),
    allow_subscribe character varying(60),
    sdp_owner character varying(40),
    sdp_session character varying(40),
    tos_audio character varying(10),
    tos_video character varying(10),
    sub_min_expiry integer,
    from_domain character varying(40),
    from_user character varying(40),
    mwi_from_user character varying(40),
    dtls_verify character varying(40),
    dtls_rekey character varying(40),
    dtls_cert_file character varying(200),
    dtls_private_key character varying(200),
    dtls_cipher character varying(200),
    dtls_ca_file character varying(200),
    dtls_ca_path character varying(200),
    dtls_setup character varying(60),
    srtp_tag_32 character varying(60),
    media_address character varying(40),
    redirect_method character varying(60),
    set_var text,
    cos_audio integer,
    cos_video integer,
    message_context character varying(40),
    force_avp character varying(60),
    media_use_received_transport character varying(60),
    accountcode character varying(80),
    user_eq_phone character varying(60),
    moh_passthrough character varying(60),
    media_encryption_optimistic character varying(60),
    rpid_immediate character varying(60),
    g726_non_standard character varying(60),
    rtp_keepalive integer,
    rtp_timeout integer,
    rtp_timeout_hold integer,
    bind_rtp_to_media_address character varying(60),
    voicemail_extension character varying(40),
    mwi_subscribe_replaces_unsolicited character varying(60),
    deny character varying(95),
    permit character varying(95),
    acl character varying(40),
    contact_deny character varying(95),
    contact_permit character varying(95),
    contact_acl character varying(40),
    subscribe_context character varying(40),
    fax_detect_timeout integer,
    contact_user character varying(80),
    preferred_codec_only character varying(60),
    asymmetric_rtp_codec character varying(60),
    rtcp_mux character varying(60),
    allow_overlap character varying(60),
    refer_blind_progress character varying(60),
    notify_early_inuse_ringing character varying(60),
    max_audio_streams integer,
    max_video_streams integer,
    webrtc character varying(60),
    dtls_fingerprint character varying(60),
    incoming_mwi_mailbox character varying(40),
    bundle character varying(60),
    dtls_auto_generate_cert character varying(60),
    follow_early_media_fork character varying(60),
    accept_multiple_sdp_answers character varying(60),
    suppress_q850_reason_headers character varying(60),
    trust_connected_line character varying(60),
    send_connected_line character varying(60),
    ignore_183_without_sdp character varying(60),
    codec_prefs_incoming_offer character varying(128),
    codec_prefs_outgoing_offer character varying(128),
    codec_prefs_incoming_answer character varying(128),
    codec_prefs_outgoing_answer character varying(128),
    stir_shaken character varying(60),
    send_history_info character varying(60),
    allow_unauthenticated_options character varying(60),
    t38_bind_udptl_to_media_address character varying(60),
    geoloc_incoming_call_profile character varying(80),
    geoloc_outgoing_call_profile character varying(80),
    incoming_call_offer_pref character varying(60),
    outgoing_call_offer_pref character varying(60),
    stir_shaken_profile character varying(80),
    security_negotiation character varying(60),
    security_mechanisms character varying(512),
    send_aoc character varying(60),
    overlap_context character varying(80),
    tenantid character varying(80),
    suppress_moh_on_sendonly character varying(60),
    follow_redirect_methods character varying(95),
    rtp_port_start integer,
    rtp_port_end integer
);

CREATE TABLE ps_globals (
    id character varying(40) NOT NULL,
    max_forwards integer,
    user_agent character varying(255),
    default_outbound_endpoint character varying(40),
    debug character varying(40),
    endpoint_identifier_order character varying(40),
    max_initial_qualify_time integer,
    default_from_user character varying(80),
    keep_alive_interval integer,
    regcontext character varying(80),
    contact_expiration_check_interval integer,
    default_voicemail_extension character varying(40),
    disable_multi_domain character varying(60),
    unidentified_request_count integer,
    unidentified_request_period integer,
    unidentified_request_prune_interval integer,
    default_realm character varying(40),
    mwi_tps_queue_high integer,
    mwi_tps_queue_low integer,
    mwi_disable_initial_unsolicited character varying(60),
    ignore_uri_user_options character varying(60),
    use_callerid_contact character varying(60),
    send_contact_status_on_update_registration character varying(60),
    taskprocessor_overload_trigger character varying(60),
    norefersub character varying(60),
    allow_sending_180_after_183 character varying(60),
    all_codecs_on_empty_reinvite character varying(60),
    default_auth_algorithms_uas character varying(1024),
    default_auth_algorithms_uac character varying(1024)
);

CREATE TABLE ps_registrations (
    id character varying(255) NOT NULL,
    auth_rejection_permanent character varying(60),
    client_uri character varying(255),
    contact_user character varying(40),
    expiration integer,
    max_retries integer,
    outbound_auth character varying(255),
    outbound_proxy character varying(255),
    retry_interval integer,
    forbidden_retry_interval integer,
    server_uri character varying(255),
    transport character varying(40),
    support_path character varying(60),
    fatal_retry_interval integer,
    line character varying(60),
    endpoint character varying(255),
    support_outbound character varying(60),
    contact_header_params character varying(255),
    max_random_initial_delay integer,
    security_negotiation character varying(60),
    security_mechanisms character varying(512)
);

CREATE TABLE ps_subscription_persistence (
    id character varying(40) NOT NULL,
    packet character varying(2048),
    src_name character varying(128),
    src_port integer,
    transport_key character varying(64),
    local_name character varying(128),
    local_port integer,
    cseq integer,
    tag character varying(128),
    endpoint character varying(40),
    expires integer,
    contact_uri character varying(256),
    prune_on_boot character varying(60),
    generator_data text
);

CREATE TABLE ps_systems (
    id character varying(40) NOT NULL,
    timer_t1 integer,
    timer_b integer,
    compact_headers character varying(60),
    threadpool_initial_size integer,
    threadpool_auto_increment integer,
    threadpool_idle_timeout integer,
    threadpool_max_size integer,
    disable_tcp_switch character varying(60),
    follow_early_media_fork character varying(60),
    accept_multiple_sdp_answers character varying(60),
    disable_rport character varying(60),
    taskpool_minimum_size integer,
    taskpool_initial_size integer,
    taskpool_auto_increment integer,
    taskpool_idle_timeout integer,
    taskpool_max_size integer
);

CREATE TABLE ps_transports (
    id character varying(40) NOT NULL,
    async_operations integer,
    bind character varying(40),
    ca_list_file character varying(200),
    cert_file character varying(200),
    cipher character varying(200),
    domain character varying(40),
    external_media_address character varying(40),
    external_signaling_address character varying(40),
    external_signaling_port integer,
    method character varying(60),
    local_net character varying(40),
    password character varying(40),
    priv_key_file character varying(200),
    protocol character varying(60),
    require_client_cert character varying(60),
    verify_client character varying(60),
    verify_server character varying(60),
    tos character varying(10),
    cos integer,
    allow_reload character varying(60),
    symmetric_transport character varying(60),
    allow_wildcard_certs character varying(60),
    tcp_keepalive_enable boolean,
    tcp_keepalive_idle_time integer,
    tcp_keepalive_interval_time integer,
    tcp_keepalive_probe_count integer,
    external_signaling_hostname character varying(40)
);

ALTER TABLE ONLY musiconhold_entry
    ADD CONSTRAINT musiconhold_entry_pkey PRIMARY KEY (name, "position");

ALTER TABLE ONLY musiconhold
    ADD CONSTRAINT musiconhold_pkey PRIMARY KEY (name);

ALTER TABLE ONLY ps_aors
    ADD CONSTRAINT ps_aors_id_key UNIQUE (id);

ALTER TABLE ONLY ps_auths
    ADD CONSTRAINT ps_auths_id_key UNIQUE (id);

ALTER TABLE ONLY ps_contacts
    ADD CONSTRAINT ps_contacts_id_key UNIQUE (id);

ALTER TABLE ONLY ps_contacts
    ADD CONSTRAINT ps_contacts_uq UNIQUE (id, reg_server);

ALTER TABLE ONLY ps_domain_aliases
    ADD CONSTRAINT ps_domain_aliases_id_key UNIQUE (id);

ALTER TABLE ONLY ps_endpoint_id_ips
    ADD CONSTRAINT ps_endpoint_id_ips_id_key UNIQUE (id);

ALTER TABLE ONLY ps_endpoints
    ADD CONSTRAINT ps_endpoints_id_key UNIQUE (id);

ALTER TABLE ONLY ps_globals
    ADD CONSTRAINT ps_globals_id_key UNIQUE (id);

ALTER TABLE ONLY ps_registrations
    ADD CONSTRAINT ps_registrations_id_key UNIQUE (id);

ALTER TABLE ONLY ps_subscription_persistence
    ADD CONSTRAINT ps_subscription_persistence_id_key UNIQUE (id);

ALTER TABLE ONLY ps_systems
    ADD CONSTRAINT ps_systems_id_key UNIQUE (id);

ALTER TABLE ONLY ps_transports
    ADD CONSTRAINT ps_transports_id_key UNIQUE (id);

CREATE INDEX ps_aors_id ON ps_aors USING btree (id);

CREATE INDEX ps_aors_qualifyfreq_contact ON ps_aors USING btree (qualify_frequency, contact);

CREATE INDEX ps_auths_id ON ps_auths USING btree (id);

CREATE INDEX ps_contacts_id ON ps_contacts USING btree (id);

CREATE INDEX ps_contacts_qualifyfreq_exp ON ps_contacts USING btree (qualify_frequency, expiration_time);

CREATE INDEX ps_domain_aliases_id ON ps_domain_aliases USING btree (id);

CREATE INDEX ps_endpoint_id_ips_id ON ps_endpoint_id_ips USING btree (id);

CREATE INDEX ps_endpoints_id ON ps_endpoints USING btree (id);

CREATE INDEX ps_globals_id ON ps_globals USING btree (id);

CREATE INDEX ps_registrations_id ON ps_registrations USING btree (id);

CREATE INDEX ps_subscription_persistence_id ON ps_subscription_persistence USING btree (id);

CREATE INDEX ps_systems_id ON ps_systems USING btree (id);

CREATE INDEX ps_transports_id ON ps_transports USING btree (id);

ALTER TABLE ONLY musiconhold_entry
    ADD CONSTRAINT fk_musiconhold_entry_name_musiconhold FOREIGN KEY (name) REFERENCES musiconhold(name);


-- Static realtime: files such as pjsip.conf, extensions.conf, ari.conf, cel.conf are served from here.
CREATE TABLE ast_config_static (
  id serial PRIMARY KEY,
  cat_metric int NOT NULL DEFAULT 0,
  var_metric int NOT NULL DEFAULT 0,
  commented int NOT NULL DEFAULT 0,
  filename varchar(128) NOT NULL,
  category varchar(128) NOT NULL,
  var_name varchar(128) NOT NULL,
  var_val text NOT NULL
);
CREATE INDEX ON ast_config_static(filename, cat_metric, var_metric);

-- Transports live in ps_transports; Asterisk reads them as pjsip.conf through this view,
-- because PJSIP does not support plain realtime for transports.
CREATE VIEW ast_config AS
  SELECT id, cat_metric, var_metric, commented, filename, category, var_name, var_val FROM ast_config_static
  UNION ALL
  SELECT (100000 + 100 * t.rn + kv.ord)::int, (1000 + t.rn)::int, kv.ord::int, 0, 'pjsip.conf', t.id, kv.k, kv.v
  FROM (SELECT p.*, row_number() OVER (ORDER BY p.id) rn FROM ps_transports p) t
  CROSS JOIN LATERAL (
    SELECT 'type' k, 'transport' v, 0 ord
    UNION ALL
    SELECT j.key, j.value, 1 + row_number() OVER (ORDER BY j.key)
    FROM jsonb_each_text(to_jsonb(t) - 'id' - 'rn') j WHERE j.value IS NOT NULL AND j.value <> ''
  ) kv;

CREATE TABLE cdr (
  id bigserial PRIMARY KEY,
  start timestamptz, answer timestamptz, ended timestamptz,
  clid varchar(120), src varchar(120), dst varchar(120), dcontext varchar(120),
  channel varchar(160), dstchannel varchar(160), lastapp varchar(80), lastdata varchar(255),
  duration int, billsec int, disposition varchar(45), amaflags varchar(45),
  accountcode varchar(80), uniqueid varchar(150), linkedid varchar(150), sequence int, userfield varchar(255)
);
CREATE INDEX ON cdr(linkedid);
CREATE INDEX ON cdr(accountcode, start DESC);

CREATE TABLE cel (
  id bigserial PRIMARY KEY,
  eventtype varchar(30) NOT NULL,
  eventtime timestamptz NOT NULL,
  cid_name varchar(120), cid_num varchar(120), cid_ani varchar(120), cid_rdnis varchar(120), cid_dnid varchar(120),
  exten varchar(120), context varchar(120), channame varchar(160), appname varchar(80), appdata varchar(255),
  amaflags int, accountcode varchar(80), peeraccount varchar(80), uniqueid varchar(150), linkedid varchar(150),
  userfield varchar(255), peer varchar(160), userdeftype varchar(255), extra text
);
CREATE INDEX ON cel(linkedid, eventtime);
CREATE INDEX ON cel(accountcode, eventtime DESC);
