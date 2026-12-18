-- Native workspaces. Loaded once, after common tables, in the migration transaction.

-- The embedded engine and recovery engine have separate schema histories.

-- Keep constraints and project ownership checks in the database.

-- Resources

CREATE TABLE agents (
    id text NOT NULL,
    node_id text,
    auth_token_hash text NOT NULL,
    auth_token_prefix text DEFAULT ''::text NOT NULL,
    hostname text DEFAULT ''::text NOT NULL,
    agent_version text DEFAULT ''::text NOT NULL,
    os_family text DEFAULT ''::text NOT NULL,
    os_distro text DEFAULT ''::text NOT NULL,
    os_version text DEFAULT ''::text NOT NULL,
    kernel_version text DEFAULT ''::text NOT NULL,
    arch text DEFAULT ''::text NOT NULL,
    capabilities_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'enrolled'::text NOT NULL,
    last_heartbeat_at timestamp with time zone,
    last_metrics_at timestamp with time zone,
    last_remote_addr text DEFAULT ''::text NOT NULL,
    enrolled_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    role text DEFAULT 'node'::text NOT NULL,
    remnawave_connection_id text
);

CREATE TABLE health_incident_mutes (
    node_id text NOT NULL,
    problem_key text NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_suppressions (
    id text NOT NULL,
    node_id text NOT NULL,
    suppress_health boolean DEFAULT false NOT NULL,
    suppress_cu boolean DEFAULT false NOT NULL,
    suppress_abuse boolean DEFAULT false NOT NULL,
    suppress_telegram boolean DEFAULT false NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    expires_at timestamp with time zone,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    revoked_at timestamp with time zone,
    revoked_by text DEFAULT ''::text NOT NULL,
    revoke_reason text DEFAULT ''::text NOT NULL,
    state text DEFAULT 'active'::text NOT NULL,
    reactivation_checked boolean DEFAULT false NOT NULL
);

CREATE TABLE nodes (
    id text NOT NULL,
    name text NOT NULL,
    remnawave_node_id text,
    connection_id text,
    ip text NOT NULL,
    ssh_port integer DEFAULT 22 NOT NULL,
    ssh_user text DEFAULT 'root'::text NOT NULL,
    ssh_key_encrypted text,
    ssh_auth_mode text DEFAULT 'key'::text NOT NULL,
    provider_plugin_id text,
    provider_instance_id text,
    provisioning_mode text DEFAULT 'manual'::text NOT NULL,
    provider_bundle_id text DEFAULT ''::text NOT NULL,
    provider_account_id text DEFAULT ''::text NOT NULL,
    provider_resource_id text DEFAULT ''::text NOT NULL,
    provider_plan_code text DEFAULT ''::text NOT NULL,
    location_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    tags_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    node_type text DEFAULT 'worker'::text NOT NULL,
    pools_json jsonb DEFAULT '["default"]'::jsonb NOT NULL,
    weight integer DEFAULT 100 NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    status text DEFAULT 'planned'::text NOT NULL,
    traffic_status text DEFAULT 'standby'::text NOT NULL,
    agent_status text DEFAULT 'unknown'::text NOT NULL,
    last_seen_at timestamp with time zone,
    domain text DEFAULT ''::text NOT NULL,
    dns_mode text DEFAULT 'manual'::text NOT NULL,
    cert_mode text DEFAULT 'none'::text NOT NULL,
    domain_config_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    security_profile_id text DEFAULT ''::text NOT NULL,
    monitoring_config_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    recovery_config_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    notes text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    source text DEFAULT 'manual'::text NOT NULL,
    management_mode text DEFAULT 'unmanaged'::text NOT NULL,
    health_status text DEFAULT 'unknown'::text NOT NULL,
    display_name text DEFAULT ''::text NOT NULL,
    country_code text DEFAULT ''::text NOT NULL,
    country_name text DEFAULT ''::text NOT NULL,
    city text DEFAULT ''::text NOT NULL,
    os_family text DEFAULT ''::text NOT NULL,
    os_distro text DEFAULT ''::text NOT NULL,
    os_version text DEFAULT ''::text NOT NULL,
    kernel_version text DEFAULT ''::text NOT NULL,
    arch text DEFAULT ''::text NOT NULL,
    capabilities_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    node_port integer DEFAULT 3000 NOT NULL,
    remnawave_secret_key text DEFAULT ''::text NOT NULL,
    config_profile_uuid text DEFAULT ''::text NOT NULL,
    custom_geo_files jsonb DEFAULT '[]'::jsonb NOT NULL,
    runtime_mode text DEFAULT 'unknown'::text NOT NULL,
    cert_issuer text,
    cert_not_after timestamp with time zone,
    cert_days_left integer,
    cert_dns_names text[],
    cert_serial_hex text,
    cert_checked_at timestamp with time zone,
    cert_last_error text,
    cert_source text,
    last_security_check_status text DEFAULT ''::text NOT NULL,
    last_security_check_started_at timestamp with time zone,
    last_security_check_finished_at timestamp with time zone,
    last_security_check_result_json jsonb DEFAULT '{}'::jsonb,
    last_security_check_error text DEFAULT ''::text NOT NULL,
    last_security_check_warnings text[] DEFAULT '{}'::text[] NOT NULL,
    last_security_services_overall text DEFAULT ''::text NOT NULL,
    last_security_services_checked_at timestamp with time zone,
    last_security_services_report_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    remnawave_deleted_at timestamp with time zone,
    domain_source text DEFAULT ''::text NOT NULL,
    uplink_mbps integer DEFAULT 0 NOT NULL,
    project_id text,
    ssh_secret_id text DEFAULT ''::text NOT NULL
);

CREATE TABLE agent_tasks (
    id text NOT NULL,
    node_id text,
    agent_id text,
    kind text NOT NULL,
    payload_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    leased_at timestamp with time zone,
    lease_expires_at timestamp with time zone,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    result_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    error_message text DEFAULT ''::text NOT NULL,
    created_by text DEFAULT 'admin'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    remnawave_connection_id text
);

CREATE TABLE abuse_incidents (
    id text NOT NULL,
    status text DEFAULT 'open'::text NOT NULL,
    severity text DEFAULT 'medium'::text NOT NULL,
    user_uuid text,
    user_username text DEFAULT ''::text NOT NULL,
    node_id text,
    connection_unit_id text,
    title text DEFAULT ''::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    trigger_type text DEFAULT 'manual'::text NOT NULL,
    detected_by text DEFAULT 'detector'::text NOT NULL,
    evidence_snapshot_id text DEFAULT ''::text NOT NULL,
    evidence_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    suggested_actions_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    executed_actions_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    notes_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    opened_by text DEFAULT 'detector'::text NOT NULL,
    closed_reason text DEFAULT ''::text NOT NULL,
    closed_by text DEFAULT ''::text NOT NULL,
    opened_at timestamp with time zone DEFAULT now() NOT NULL,
    resolved_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    evidence_hash text
);

CREATE TABLE abuse_policy (
    id integer DEFAULT 1 NOT NULL,
    policy_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by text DEFAULT 'system'::text NOT NULL,
    CONSTRAINT abuse_policy_id_check CHECK ((id = 1))
);

CREATE TABLE decoy_site_deployments (
    id text NOT NULL,
    template_id text NOT NULL,
    node_id text,
    connection_unit_id text,
    gateway_id text,
    host_id text,
    domain text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    deploy_status text DEFAULT 'not_installed'::text NOT NULL,
    deployed_path text DEFAULT ''::text NOT NULL,
    service_type text DEFAULT 'static'::text NOT NULL,
    web_server text DEFAULT 'caddy'::text NOT NULL,
    last_deployed_at timestamp with time zone,
    last_checked_at timestamp with time zone,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT decoy_site_deployments_target_required CHECK (((node_id IS NOT NULL) OR (connection_unit_id IS NOT NULL) OR (gateway_id IS NOT NULL) OR (host_id IS NOT NULL)))
);

CREATE TABLE node_config_contributions (
    id text NOT NULL,
    node_id text NOT NULL,
    bundle_id text NOT NULL,
    version_id text NOT NULL,
    profile_role text NOT NULL,
    body_fragment_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    inbound_tags_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    outbound_tags_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    content_hash text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    applied_at timestamp with time zone,
    CONSTRAINT chk_node_config_contribution_role CHECK ((profile_role = ANY (ARRAY['entry'::text, 'transit'::text, 'exit'::text, 'utility'::text]))),
    CONSTRAINT chk_node_config_contribution_status CHECK ((status = ANY (ARRAY['active'::text, 'superseded'::text, 'pending_remove'::text])))
);

CREATE TABLE node_services (
    id bigint NOT NULL,
    node_id text NOT NULL,
    agent_id text,
    name text NOT NULL,
    state text DEFAULT 'unknown'::text NOT NULL,
    sub_state text DEFAULT ''::text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    ts timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE external_probe_providers (
    id text NOT NULL,
    name text NOT NULL,
    type text NOT NULL,
    region text DEFAULT ''::text NOT NULL,
    credential_secret_id text,
    status text DEFAULT 'enabled'::text NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE abuse_incident_events (
    id bigint NOT NULL,
    incident_id text NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL,
    actor text DEFAULT 'system'::text NOT NULL,
    event_type text NOT NULL,
    message text DEFAULT ''::text NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL
);

CREATE TABLE abuse_qos_overrides (
    id text NOT NULL,
    user_uuid text NOT NULL,
    user_username text DEFAULT ''::text NOT NULL,
    node_id text,
    rate_kbps integer NOT NULL,
    expires_at timestamp with time zone,
    reason text DEFAULT ''::text NOT NULL,
    incident_id text,
    created_by text DEFAULT 'operator'::text NOT NULL,
    created_by_id text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    revoked_at timestamp with time zone,
    revoked_by text DEFAULT ''::text NOT NULL,
    revoke_reason text DEFAULT ''::text NOT NULL,
    state text DEFAULT 'active'::text NOT NULL
);

CREATE TABLE abuse_signals (
    id bigint NOT NULL,
    detected_at timestamp with time zone DEFAULT now() NOT NULL,
    source text NOT NULL,
    user_uuid text,
    user_username text DEFAULT ''::text NOT NULL,
    node_id text,
    connection_unit_id text,
    signal_type text NOT NULL,
    severity text DEFAULT 'medium'::text NOT NULL,
    metric_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    threshold_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    incident_id text
);

CREATE TABLE admin_onboarding (
    admin_id text NOT NULL,
    track text DEFAULT ''::text NOT NULL,
    step text DEFAULT 'welcome'::text NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    context_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT admin_onboarding_status_chk CHECK ((status = ANY (ARRAY['active'::text, 'completed'::text, 'dismissed'::text]))),
    CONSTRAINT admin_onboarding_track_chk CHECK ((track = ANY (ARRAY[''::text, 'expert'::text, 'novice'::text])))
);

CREATE TABLE agent_enrollment_token_targets (
    token_id text NOT NULL,
    node_id text NOT NULL,
    allowed_ip text NOT NULL,
    claimed_at timestamp with time zone,
    claimed_by_agent text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ssh_port integer DEFAULT 22 NOT NULL,
    ssh_user text DEFAULT 'root'::text NOT NULL,
    enrollment_token_hash text
);

CREATE TABLE agent_enrollment_tokens (
    id text NOT NULL,
    node_id text,
    token_hash text NOT NULL,
    token_prefix text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone,
    used_by_agent text,
    created_by text DEFAULT 'admin'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    role text DEFAULT 'node'::text NOT NULL,
    remnawave_connection_id text,
    token_kind text DEFAULT 'single'::text NOT NULL,
    project_id text,
    enrollment_scope text DEFAULT 'known_ips'::text NOT NULL,
    revoked_at timestamp with time zone
);

CREATE TABLE agent_update_jobs (
    id text NOT NULL,
    node_id text NOT NULL,
    task_id text,
    target_version text NOT NULL,
    source_version text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    error_message text DEFAULT ''::text NOT NULL,
    created_by text DEFAULT 'admin'::text NOT NULL,
    bulk_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    verified_outcome_required boolean DEFAULT false NOT NULL,
    is_downgrade boolean DEFAULT false NOT NULL
);

CREATE TABLE agent_update_rollout_nodes (
    rollout_id text NOT NULL,
    node_id text NOT NULL,
    ordinal integer NOT NULL,
    phase text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'waiting'::text NOT NULL,
    job_id text,
    reason text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT agent_update_rollout_nodes_phase_check CHECK ((phase = ANY (ARRAY[''::text, 'canary'::text, 'rolling'::text]))),
    CONSTRAINT agent_update_rollout_nodes_status_check CHECK ((status = ANY (ARRAY['waiting'::text, 'in_progress'::text, 'succeeded'::text, 'failed'::text, 'skipped'::text, 'blocked'::text])))
);

CREATE TABLE agent_update_rollouts (
    id text NOT NULL,
    requested_version text NOT NULL,
    target_version text NOT NULL,
    release_json jsonb NOT NULL,
    status text DEFAULT 'canary'::text NOT NULL,
    max_parallel integer NOT NULL,
    canary_size integer NOT NULL,
    stop_on_failure boolean DEFAULT true NOT NULL,
    error_message text DEFAULT ''::text NOT NULL,
    created_by text DEFAULT 'admin'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    CONSTRAINT agent_update_rollouts_canary_size_check CHECK (((canary_size >= 1) AND (canary_size <= 100))),
    CONSTRAINT agent_update_rollouts_max_parallel_check CHECK (((max_parallel >= 1) AND (max_parallel <= 100))),
    CONSTRAINT agent_update_rollouts_status_check CHECK ((status = ANY (ARRAY['canary'::text, 'rolling'::text, 'stopping'::text, 'succeeded'::text, 'failed'::text])))
);

CREATE TABLE axottle_flow_configurator (
    bundle_id text NOT NULL,
    mode text DEFAULT 'inject_hosts'::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    fingerprint text DEFAULT ''::text NOT NULL,
    disable_xhttp_ping boolean DEFAULT false NOT NULL,
    xhttp jsonb DEFAULT '{}'::jsonb NOT NULL,
    tcp_relays text DEFAULT ''::text NOT NULL
);

CREATE TABLE axottle_flow_presets (
    project_id text NOT NULL,
    name text NOT NULL,
    mode text NOT NULL,
    fingerprint text NOT NULL,
    balancer_settings jsonb NOT NULL,
    disable_xhttp_ping boolean DEFAULT false NOT NULL,
    xhttp jsonb DEFAULT '{}'::jsonb NOT NULL
);

CREATE TABLE axottle_fork_xray_points (
    project text NOT NULL,
    flow text NOT NULL,
    connection text NOT NULL,
    slot text NOT NULL,
    pinned text DEFAULT ''::text NOT NULL,
    owned text DEFAULT ''::text NOT NULL,
    copy_name text DEFAULT ''::text NOT NULL,
    seen_host text DEFAULT ''::text NOT NULL,
    seen_version text DEFAULT ''::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE axottle_path_history (
    project_id text NOT NULL,
    node_id text NOT NULL,
    source text NOT NULL,
    ts bigint NOT NULL,
    reading jsonb NOT NULL
);

CREATE TABLE connection_bundle_nodes (
    id text NOT NULL,
    bundle_id text NOT NULL,
    node_id text NOT NULL,
    flow_role text DEFAULT 'entry'::text NOT NULL,
    generated_config_profile_id text,
    visible_in_subscription boolean DEFAULT true NOT NULL,
    is_default_exit boolean DEFAULT false NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    weight integer DEFAULT 100 NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE connection_bundle_versions (
    id text NOT NULL,
    bundle_id text NOT NULL,
    version_number integer NOT NULL,
    version_type text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    graph_snapshot_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    normalized_model_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    compile_plan_id text,
    applied_at timestamp with time zone,
    created_by text DEFAULT 'admin'::text NOT NULL,
    message text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE connection_bundles (
    id text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    work_state text DEFAULT 'draft_saved'::text NOT NULL,
    mode text DEFAULT 'standalone'::text NOT NULL,
    ownership text DEFAULT 'managed_by_flow_builder'::text NOT NULL,
    default_gateway_id text,
    active_version_id text,
    draft_version_id text,
    internal_squad_id text,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by text DEFAULT 'admin'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    display_name text DEFAULT ''::text NOT NULL,
    server_description text DEFAULT ''::text NOT NULL,
    balancer_settings_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    project_id text
);

CREATE TABLE core_flow_system_squads (
    connection_id text NOT NULL,
    project_id text NOT NULL,
    squad_uuid text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE core_geo_clients (
    project_id text NOT NULL,
    token text NOT NULL,
    meta jsonb NOT NULL,
    sing bytea,
    clash bytea,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE core_geo_delivery (
    project_id text NOT NULL,
    options jsonb NOT NULL
);

CREATE TABLE core_geo_direct (
    project_id text NOT NULL,
    version bigint NOT NULL,
    release jsonb NOT NULL,
    policy jsonb NOT NULL,
    flows jsonb NOT NULL,
    edited_by text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE core_geo_template_sync (
    project_id text NOT NULL,
    version bigint NOT NULL,
    total integer NOT NULL,
    changed integer NOT NULL
);

CREATE TABLE core_status_pages (
    project_id text NOT NULL,
    slug text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    draft jsonb NOT NULL,
    published jsonb,
    archive jsonb DEFAULT '{}'::jsonb NOT NULL,
    edited_at timestamp with time zone DEFAULT now() NOT NULL,
    edited_by text DEFAULT ''::text NOT NULL,
    published_at timestamp with time zone,
    public_origin text DEFAULT ''::text NOT NULL,
    subscription_probe text DEFAULT ''::text NOT NULL
);

CREATE TABLE core_subscription_themes (
    project_id text NOT NULL,
    slug text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    draft jsonb NOT NULL,
    published jsonb,
    published_at timestamp with time zone,
    edited_by text NOT NULL,
    edited_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE decoy_site_templates (
    id text NOT NULL,
    slug text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    category text DEFAULT 'utility'::text NOT NULL,
    preview_image text DEFAULT ''::text NOT NULL,
    tags_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    default_config_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    files_path text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'available'::text NOT NULL,
    sort_order integer DEFAULT 100 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE egress_policy (
    id smallint DEFAULT 1 NOT NULL,
    categories_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    auto_reapply boolean DEFAULT false NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    CONSTRAINT egress_policy_id_check CHECK ((id = 1))
);

CREATE TABLE external_probe_results (
    id bigint NOT NULL,
    provider_id text NOT NULL,
    connection_unit_id text,
    route_rule_block_id text,
    probe_type text NOT NULL,
    target text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    latency_ms integer,
    error text DEFAULT ''::text NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    node_id text,
    entry_block_id text
);

CREATE TABLE flow_balancers (
    id text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    node_group_id text NOT NULL,
    policy_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    project_id text
);

CREATE TABLE flow_blocks (
    id text NOT NULL,
    bundle_id text NOT NULL,
    graph_id text NOT NULL,
    type text NOT NULL,
    position_x double precision DEFAULT 0 NOT NULL,
    position_y double precision DEFAULT 0 NOT NULL,
    data_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'ok'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    node_domain_id text
);

CREATE TABLE flow_compile_plans (
    id text NOT NULL,
    bundle_id text NOT NULL,
    version_id text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    summary_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    diff_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    warnings_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    errors_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE flow_destination_failure_windows (
    id bigint NOT NULL,
    connection_unit_id text NOT NULL,
    node_id text NOT NULL,
    block_id text DEFAULT ''::text NOT NULL,
    domain text NOT NULL,
    failure_class text NOT NULL,
    source text NOT NULL,
    bucket_start timestamp with time zone NOT NULL,
    bucket_seconds integer DEFAULT 300 NOT NULL,
    failures bigint DEFAULT 0 NOT NULL,
    attempts bigint DEFAULT 0 NOT NULL,
    affected_sessions bigint DEFAULT 0 NOT NULL,
    observed_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT flow_destination_failure_windows_affected_sessions_check CHECK ((affected_sessions >= 0)),
    CONSTRAINT flow_destination_failure_windows_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT flow_destination_failure_windows_bucket_seconds_check CHECK (((bucket_seconds >= 60) AND (bucket_seconds <= 3600))),
    CONSTRAINT flow_destination_failure_windows_failure_class_check CHECK ((failure_class = ANY (ARRAY['dns'::text, 'tcp_timeout'::text, 'tcp_refused'::text, 'tcp_reset'::text, 'no_route'::text, 'tls_handshake'::text, 'tls_certificate'::text, 'quic_handshake'::text, 'proxy'::text, 'upstream_closed'::text]))),
    CONSTRAINT flow_destination_failure_windows_failures_check CHECK ((failures >= 0)),
    CONSTRAINT flow_destination_failure_windows_source_check CHECK ((source = ANY (ARRAY['xray_error_log'::text, 'synthetic_probe'::text, 'support_report'::text])))
);

CREATE TABLE flow_edges (
    id text NOT NULL,
    bundle_id text NOT NULL,
    graph_id text NOT NULL,
    source_block_id text NOT NULL,
    target_block_id text NOT NULL,
    edge_type text DEFAULT 'flow'::text NOT NULL,
    condition_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE flow_generated_config_profiles (
    id text NOT NULL,
    bundle_id text NOT NULL,
    config_role text NOT NULL,
    remnawave_config_profile_id text,
    name text NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    ownership text DEFAULT 'managed_by_flow_builder'::text NOT NULL,
    json_hash text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    body_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    remnawave_subscription_template_id text
);

CREATE TABLE flow_generated_resources (
    id text NOT NULL,
    bundle_id text NOT NULL,
    version_id text NOT NULL,
    resource_type text NOT NULL,
    resource_id text NOT NULL,
    external_system text DEFAULT 'remnawave'::text NOT NULL,
    ownership text DEFAULT 'managed_by_flow_builder'::text NOT NULL,
    last_synced_at timestamp with time zone,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE flow_graphs (
    id text NOT NULL,
    bundle_id text NOT NULL,
    version_id text,
    status text DEFAULT 'draft'::text NOT NULL,
    layout_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE franchise_access (
    service text NOT NULL,
    chat bigint NOT NULL,
    slot text NOT NULL,
    remote_id bigint NOT NULL,
    expires timestamp with time zone NOT NULL
);

CREATE TABLE franchise_claims (
    resource text NOT NULL,
    service text NOT NULL
);

CREATE TABLE franchise_clients (
    service text NOT NULL,
    chat bigint NOT NULL,
    joined timestamp with time zone DEFAULT now() NOT NULL,
    seen timestamp with time zone DEFAULT now() NOT NULL,
    ref bigint
);

CREATE TABLE franchise_events (
    service text NOT NULL,
    update_id bigint NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE franchise_history (
    service text NOT NULL,
    revision bigint NOT NULL,
    actor text NOT NULL,
    config jsonb NOT NULL,
    action text NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE franchise_orders (
    id text NOT NULL,
    service text NOT NULL,
    chat bigint NOT NULL,
    plan jsonb NOT NULL,
    amount bigint NOT NULL,
    currency text NOT NULL,
    status text NOT NULL,
    charge text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    paid timestamp with time zone,
    delivered timestamp with time zone,
    target timestamp with time zone,
    attempt integer DEFAULT 0 NOT NULL,
    retry timestamp with time zone DEFAULT now() NOT NULL,
    notice timestamp with time zone,
    detail text DEFAULT ''::text NOT NULL
);

CREATE TABLE franchise_photos (
    service text NOT NULL,
    source_hash text NOT NULL,
    file_id text NOT NULL,
    unique_id text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE franchise_replies (
    service text NOT NULL,
    update_id bigint NOT NULL,
    epoch bigint NOT NULL,
    payload jsonb NOT NULL,
    attempt integer DEFAULT 0 NOT NULL,
    due timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE franchise_services (
    id text NOT NULL,
    project_id text NOT NULL,
    revision bigint NOT NULL,
    draft jsonb NOT NULL,
    live jsonb,
    published bigint,
    bot_id bigint,
    username text DEFAULT ''::text NOT NULL,
    running boolean DEFAULT false NOT NULL,
    cursor_id bigint DEFAULT 0 NOT NULL,
    owner text,
    lease_until timestamp with time zone,
    seen timestamp with time zone,
    fault text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    modified timestamp with time zone DEFAULT now() NOT NULL,
    send_after timestamp with time zone,
    deletion jsonb
);

CREATE TABLE franchise_setup (
    service text NOT NULL,
    connection text NOT NULL,
    page text DEFAULT ''::text NOT NULL,
    squad text DEFAULT ''::text NOT NULL
);

CREATE TABLE geo_asset_assignments (
    node_id text NOT NULL,
    profile_id text NOT NULL,
    last_sync_requested_at timestamp with time zone,
    last_sync_task_id text,
    last_sync_finished_at timestamp with time zone,
    last_sync_status text DEFAULT 'pending'::text NOT NULL,
    last_sync_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    prev_snapshot_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    last_sync_kind text DEFAULT 'sync'::text NOT NULL
);

CREATE TABLE geo_asset_files (
    id text NOT NULL,
    name text NOT NULL,
    sha256 character(64) NOT NULL,
    size_bytes bigint DEFAULT 0 NOT NULL,
    blob bytea NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    project_id text
);

CREATE TABLE geo_asset_node_state (
    node_id text NOT NULL,
    file_name text NOT NULL,
    expected_sha256 character(64) DEFAULT ''::bpchar NOT NULL,
    actual_sha256 character(64) DEFAULT ''::bpchar NOT NULL,
    actual_bytes bigint DEFAULT 0 NOT NULL,
    present boolean DEFAULT false NOT NULL,
    hash_match boolean DEFAULT false NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE geo_asset_profiles (
    id text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    project_id text
);

CREATE TABLE geo_sets (
    id text NOT NULL,
    profile_id text NOT NULL,
    name text NOT NULL,
    kind text DEFAULT 'custom'::text NOT NULL,
    source_type text NOT NULL,
    source_url text DEFAULT ''::text NOT NULL,
    file_id text,
    expected_hash character(64) DEFAULT ''::bpchar NOT NULL,
    current_hash character(64) DEFAULT ''::bpchar NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    install_path text DEFAULT ''::text NOT NULL,
    last_validated_at timestamp with time zone,
    last_validated_error text DEFAULT ''::text NOT NULL,
    last_synced_at timestamp with time zone,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT geo_sets_kind_check CHECK ((kind = ANY (ARRAY['geosite'::text, 'geoip'::text, 'dat'::text, 'custom'::text]))),
    CONSTRAINT geo_sets_source_type_check CHECK ((source_type = ANY (ARRAY['uploaded_file'::text, 'remote_url'::text])))
);

CREATE TABLE haproxy_park_resources (
    id text NOT NULL,
    project_id text NOT NULL,
    kind text NOT NULL,
    name text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    spec_json jsonb NOT NULL,
    node_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT haproxy_park_resources_check CHECK (((kind = 'instance'::text) = (node_id IS NOT NULL))),
    CONSTRAINT haproxy_park_resources_kind_check CHECK ((kind = ANY (ARRAY['instance'::text, 'pool'::text, 'route'::text]))),
    CONSTRAINT haproxy_park_resources_name_check CHECK (((length(name) >= 1) AND (length(name) <= 120))),
    CONSTRAINT haproxy_park_resources_version_check CHECK ((version > 0))
);

CREATE TABLE health_actions (
    id text NOT NULL,
    target_type text NOT NULL,
    target_id text NOT NULL,
    action_type text NOT NULL,
    status text DEFAULT 'proposed'::text NOT NULL,
    requires_confirmation boolean DEFAULT true NOT NULL,
    risk_level text DEFAULT 'medium'::text NOT NULL,
    estimated_impact text DEFAULT ''::text NOT NULL,
    capability_required text DEFAULT ''::text NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    linked_task_id text,
    error_message text DEFAULT ''::text NOT NULL,
    created_by text DEFAULT 'system'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    executed_at timestamp with time zone
);

CREATE TABLE health_endpoint_status (
    node_id text NOT NULL,
    block_id text DEFAULT ''::text NOT NULL,
    host text DEFAULT ''::text NOT NULL,
    port integer NOT NULL,
    connection_unit_id text,
    protocol text DEFAULT ''::text NOT NULL,
    sni text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'unknown'::text NOT NULL,
    failure_cause text DEFAULT ''::text NOT NULL,
    latency_ms integer,
    error_message text DEFAULT ''::text NOT NULL,
    last_checked_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE health_node_egress (
    node_id text NOT NULL,
    egress_ip text DEFAULT ''::text NOT NULL,
    observed_country_code text DEFAULT ''::text NOT NULL,
    declared_country_code text DEFAULT ''::text NOT NULL,
    verdict text DEFAULT 'unknown'::text NOT NULL,
    warp_egress boolean DEFAULT false NOT NULL,
    connection_unit_id text DEFAULT ''::text NOT NULL,
    previous_ip text DEFAULT ''::text NOT NULL,
    ip_changed_at timestamp with time zone,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE health_node_status_ext (
    node_id text NOT NULL,
    reachability_status text DEFAULT 'unknown'::text NOT NULL,
    services_status text DEFAULT 'unknown'::text NOT NULL,
    handshake_status text DEFAULT 'not_implemented'::text NOT NULL,
    warp_status text DEFAULT 'unknown'::text NOT NULL,
    last_reachability_at timestamp with time zone,
    last_services_at timestamp with time zone,
    last_handshake_at timestamp with time zone,
    last_warp_at timestamp with time zone,
    failure_cause text DEFAULT ''::text NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE health_service_users (
    connection_id text NOT NULL,
    squad_uuid text NOT NULL,
    squad_name text DEFAULT 'axottle-health'::text NOT NULL,
    user_uuid text NOT NULL,
    user_username text DEFAULT ''::text NOT NULL,
    subscription_uuid text DEFAULT ''::text NOT NULL,
    probe_enabled boolean DEFAULT true NOT NULL,
    provision_status text DEFAULT 'pending'::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE health_unit_status (
    connection_unit_id text NOT NULL,
    overall_status text DEFAULT 'unknown'::text NOT NULL,
    last_checked_at timestamp with time zone,
    components_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    last_failure_cause text DEFAULT ''::text NOT NULL,
    last_failure_message text DEFAULT ''::text NOT NULL,
    failure_streak integer DEFAULT 0 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE integrations (
    id text NOT NULL,
    type text NOT NULL,
    name text NOT NULL,
    config_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'unchecked'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    root_domain text,
    zone_id text,
    credential_secret_id text,
    last_tested_at timestamp with time zone,
    last_test_message text,
    project_id text
);

CREATE TABLE node_current_status (
    node_id text NOT NULL,
    health_status text DEFAULT 'unknown'::text NOT NULL,
    agent_status text DEFAULT 'not_installed'::text NOT NULL,
    services_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    remnawave_status text DEFAULT 'unknown'::text NOT NULL,
    security_status text DEFAULT 'unknown'::text NOT NULL,
    geoasset_status text DEFAULT 'unknown'::text NOT NULL,
    drift_status text DEFAULT 'unknown'::text NOT NULL,
    notes text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    cpu_percent double precision DEFAULT 0 NOT NULL,
    mem_percent double precision DEFAULT 0 NOT NULL,
    disk_percent double precision DEFAULT 0 NOT NULL,
    load_avg_1 double precision DEFAULT 0 NOT NULL,
    uptime_seconds bigint DEFAULT 0 NOT NULL,
    last_heartbeat_at timestamp with time zone
);

CREATE TABLE node_domains (
    id text NOT NULL,
    node_id text NOT NULL,
    domain text NOT NULL,
    managed boolean DEFAULT true NOT NULL,
    dns_mode text DEFAULT 'manual'::text NOT NULL,
    cert_mode text DEFAULT 'install_later'::text NOT NULL,
    cert_issuer text DEFAULT ''::text NOT NULL,
    cert_not_after timestamp with time zone,
    cert_checked_at timestamp with time zone,
    cert_last_error text DEFAULT ''::text NOT NULL,
    dns_checked_at timestamp with time zone,
    dns_ready boolean DEFAULT false NOT NULL,
    dns_addresses jsonb DEFAULT '[]'::jsonb NOT NULL,
    dns_last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT node_domains_cert_mode_check CHECK ((cert_mode = ANY (ARRAY['none'::text, 'auto_issue'::text, 'install_later'::text, 'existing'::text]))),
    CONSTRAINT node_domains_dns_mode_check CHECK ((dns_mode = ANY (ARRAY['manual'::text, 'cloudflare_auto'::text])))
);

CREATE TABLE node_egress_region_checks (
    node_id text NOT NULL,
    agent_id text DEFAULT ''::text NOT NULL,
    project_id text DEFAULT ''::text NOT NULL,
    job_id text DEFAULT ''::text NOT NULL,
    state text DEFAULT 'idle'::text NOT NULL,
    rows_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_events (
    id bigint NOT NULL,
    node_id text NOT NULL,
    agent_id text,
    kind text NOT NULL,
    severity text DEFAULT 'info'::text NOT NULL,
    message text DEFAULT ''::text NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_existing_selfsteal (
    node_id text NOT NULL,
    service text NOT NULL,
    path text NOT NULL,
    label text DEFAULT ''::text NOT NULL,
    revision text NOT NULL,
    checked_revision text NOT NULL,
    valid boolean NOT NULL,
    check_error text DEFAULT ''::text NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_group_members (
    node_id text NOT NULL,
    group_id text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    drained boolean DEFAULT false NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    weight integer DEFAULT 100 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_groups (
    id text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    type text DEFAULT 'logical'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    policy_json jsonb DEFAULT '{"strategy": "leastPing", "probe_url": "https://www.gstatic.com/generate_204", "failure_mode": "fail_closed", "minimum_healthy": 1, "probe_timeout_seconds": 3, "probe_interval_seconds": 60}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    graph_json jsonb,
    project_id text
);

CREATE TABLE node_install_recipes (
    id text NOT NULL,
    node_id text NOT NULL,
    mode text NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    created_by text DEFAULT 'admin'::text NOT NULL,
    error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    params jsonb DEFAULT '{}'::jsonb NOT NULL
);

CREATE TABLE node_install_steps (
    id text NOT NULL,
    recipe_id text NOT NULL,
    step_order integer NOT NULL,
    type text NOT NULL,
    title text NOT NULL,
    description text,
    status text DEFAULT 'pending'::text NOT NULL,
    result jsonb DEFAULT '{}'::jsonb NOT NULL,
    error text,
    started_at timestamp with time zone,
    finished_at timestamp with time zone
);

CREATE TABLE node_ips (
    node_id text NOT NULL,
    ip text NOT NULL,
    prefix_len integer DEFAULT 0 NOT NULL,
    family text NOT NULL,
    iface text DEFAULT ''::text NOT NULL,
    gateway text DEFAULT ''::text NOT NULL,
    source text DEFAULT 'observed'::text NOT NULL,
    managed boolean DEFAULT false NOT NULL,
    role text DEFAULT 'none'::text NOT NULL,
    present boolean DEFAULT true NOT NULL,
    is_primary boolean DEFAULT false NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    on_link boolean DEFAULT false NOT NULL,
    routing_table integer DEFAULT 0 NOT NULL,
    requested_by text DEFAULT ''::text NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    standby boolean DEFAULT false NOT NULL
);

CREATE UNLOGGED TABLE node_metrics (
    id bigint NOT NULL,
    node_id text NOT NULL,
    agent_id text,
    ts timestamp with time zone DEFAULT now() NOT NULL,
    cpu_percent double precision DEFAULT 0 NOT NULL,
    load_avg_1 double precision DEFAULT 0 NOT NULL,
    load_avg_5 double precision DEFAULT 0 NOT NULL,
    load_avg_15 double precision DEFAULT 0 NOT NULL,
    mem_total_bytes bigint DEFAULT 0 NOT NULL,
    mem_used_bytes bigint DEFAULT 0 NOT NULL,
    swap_total_bytes bigint DEFAULT 0 NOT NULL,
    swap_used_bytes bigint DEFAULT 0 NOT NULL,
    disk_total_bytes bigint DEFAULT 0 NOT NULL,
    disk_used_bytes bigint DEFAULT 0 NOT NULL,
    net_rx_bytes bigint DEFAULT 0 NOT NULL,
    net_tx_bytes bigint DEFAULT 0 NOT NULL,
    net_rx_bps double precision DEFAULT 0 NOT NULL,
    net_tx_bps double precision DEFAULT 0 NOT NULL,
    uptime_seconds bigint DEFAULT 0 NOT NULL,
    extra_json jsonb DEFAULT '{}'::jsonb NOT NULL
);

CREATE TABLE node_metrics_latest (
    node_id text NOT NULL,
    cpu_percent double precision DEFAULT 0 NOT NULL,
    load_avg_1 double precision DEFAULT 0 NOT NULL,
    load_avg_5 double precision DEFAULT 0 NOT NULL,
    load_avg_15 double precision DEFAULT 0 NOT NULL,
    mem_total_bytes bigint DEFAULT 0 NOT NULL,
    mem_used_bytes bigint DEFAULT 0 NOT NULL,
    swap_total_bytes bigint DEFAULT 0 NOT NULL,
    swap_used_bytes bigint DEFAULT 0 NOT NULL,
    disk_total_bytes bigint DEFAULT 0 NOT NULL,
    disk_used_bytes bigint DEFAULT 0 NOT NULL,
    net_rx_bytes bigint DEFAULT 0 NOT NULL,
    net_tx_bytes bigint DEFAULT 0 NOT NULL,
    net_rx_bps double precision DEFAULT 0 NOT NULL,
    net_tx_bps double precision DEFAULT 0 NOT NULL,
    uptime_seconds bigint DEFAULT 0 NOT NULL,
    extra_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    reported_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_netaddr_state (
    node_id text NOT NULL,
    status text DEFAULT 'applied'::text NOT NULL,
    desired_hash text DEFAULT ''::text NOT NULL,
    applied_hash text DEFAULT ''::text NOT NULL,
    version integer DEFAULT 0 NOT NULL,
    backend text DEFAULT ''::text NOT NULL,
    persistent boolean DEFAULT false NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    rollback_deadline timestamp with time zone,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE node_network_state (
    node_id text NOT NULL,
    status text DEFAULT 'ok'::text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    interfaces_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    routes_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    rules_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE proxy_park_groups (
    id text NOT NULL,
    project_id text NOT NULL,
    name text NOT NULL,
    color text DEFAULT 'mint'::text NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE proxy_park_items (
    id text NOT NULL,
    project_id text NOT NULL,
    group_id text,
    name text NOT NULL,
    proxy_type text NOT NULL,
    address text NOT NULL,
    port integer NOT NULL,
    credential_secret_id text,
    country_code text DEFAULT ''::text NOT NULL,
    country_name text DEFAULT ''::text NOT NULL,
    city text DEFAULT ''::text NOT NULL,
    provider text DEFAULT ''::text NOT NULL,
    tags jsonb DEFAULT '[]'::jsonb NOT NULL,
    residential boolean DEFAULT false NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    health_status text DEFAULT 'unknown'::text NOT NULL,
    latency_ms integer,
    public_ip text DEFAULT ''::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    last_checked_at timestamp with time zone,
    archived_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT proxy_park_items_health_status_check CHECK ((health_status = ANY (ARRAY['unknown'::text, 'checking'::text, 'healthy'::text, 'unhealthy'::text]))),
    CONSTRAINT proxy_park_items_port_check CHECK (((port >= 1) AND (port <= 65535))),
    CONSTRAINT proxy_park_items_proxy_type_check CHECK ((proxy_type = ANY (ARRAY['socks'::text, 'http'::text])))
);

CREATE TABLE remnawave_backup_profiles (
    id text NOT NULL,
    connection_id text NOT NULL,
    name text NOT NULL,
    method text DEFAULT 'direct'::text NOT NULL,
    pg_host text DEFAULT ''::text NOT NULL,
    pg_port integer DEFAULT 5432 NOT NULL,
    pg_database text DEFAULT 'remnawave'::text NOT NULL,
    pg_username text DEFAULT ''::text NOT NULL,
    pg_password_encrypted text DEFAULT ''::text NOT NULL,
    ssh_host text DEFAULT ''::text NOT NULL,
    ssh_port integer DEFAULT 22 NOT NULL,
    ssh_user text DEFAULT ''::text NOT NULL,
    ssh_key_encrypted text DEFAULT ''::text NOT NULL,
    volume_path text DEFAULT ''::text NOT NULL,
    destination text DEFAULT 'local'::text NOT NULL,
    local_path text DEFAULT ''::text NOT NULL,
    s3_endpoint text DEFAULT ''::text NOT NULL,
    s3_bucket text DEFAULT ''::text NOT NULL,
    s3_region text DEFAULT ''::text NOT NULL,
    s3_access_key text DEFAULT ''::text NOT NULL,
    s3_secret_key_encrypted text DEFAULT ''::text NOT NULL,
    cron_expression text DEFAULT '0 3 * * *'::text NOT NULL,
    retention_days integer DEFAULT 7 NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    last_backup_at timestamp with time zone,
    last_backup_status text DEFAULT ''::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE remnawave_backups (
    id bigint NOT NULL,
    profile_id text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    size_bytes bigint DEFAULT 0 NOT NULL,
    path text DEFAULT ''::text NOT NULL,
    checksum text DEFAULT ''::text NOT NULL,
    error_message text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    agent_task_id text,
    execution_mode text DEFAULT ''::text NOT NULL,
    storage_location text DEFAULT ''::text NOT NULL
);

CREATE TABLE remnawave_connections (
    id text NOT NULL,
    name text NOT NULL,
    api_url text NOT NULL,
    api_token_encrypted text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    last_test_at timestamp with time zone,
    last_sync_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    project_id text NOT NULL
);

CREATE TABLE remnawave_database_setups (
    id text NOT NULL,
    connection_id text NOT NULL,
    status text DEFAULT 'installing'::text NOT NULL,
    stage text DEFAULT 'checking'::text NOT NULL,
    spec_json jsonb NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE UNLOGGED TABLE remnawave_hosts_snapshot (
    id text NOT NULL,
    connection_id text NOT NULL,
    remnawave_host_id text NOT NULL,
    name text NOT NULL,
    address text,
    node_ref text,
    raw_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE remnawave_metrics (
    id bigint NOT NULL,
    connection_id text NOT NULL,
    agent_id text,
    ts timestamp with time zone DEFAULT now() NOT NULL,
    cpu_percent double precision DEFAULT 0 NOT NULL,
    load_avg_1 double precision DEFAULT 0 NOT NULL,
    load_avg_5 double precision DEFAULT 0 NOT NULL,
    load_avg_15 double precision DEFAULT 0 NOT NULL,
    mem_total_bytes bigint DEFAULT 0 NOT NULL,
    mem_used_bytes bigint DEFAULT 0 NOT NULL,
    disk_total_bytes bigint DEFAULT 0 NOT NULL,
    disk_used_bytes bigint DEFAULT 0 NOT NULL,
    net_rx_bps double precision DEFAULT 0 NOT NULL,
    net_tx_bps double precision DEFAULT 0 NOT NULL,
    uptime_seconds bigint DEFAULT 0 NOT NULL,
    extra_json jsonb DEFAULT '{}'::jsonb NOT NULL
);

CREATE UNLOGGED TABLE remnawave_nodes_snapshot (
    id text NOT NULL,
    connection_id text NOT NULL,
    remnawave_node_id text NOT NULL,
    name text NOT NULL,
    status text NOT NULL,
    raw_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE remnawave_runtimes (
    connection_id text NOT NULL,
    execution_mode text DEFAULT 'auto'::text NOT NULL,
    status text DEFAULT 'unconfigured'::text NOT NULL,
    compose_file text DEFAULT ''::text NOT NULL,
    project_dir text DEFAULT ''::text NOT NULL,
    project_name text DEFAULT ''::text NOT NULL,
    postgres_container text DEFAULT ''::text NOT NULL,
    postgres_database text DEFAULT 'remnawave'::text NOT NULL,
    postgres_username text DEFAULT 'postgres'::text NOT NULL,
    app_containers_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    discovered_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    database_source_container text DEFAULT ''::text NOT NULL,
    postgres_host text DEFAULT ''::text NOT NULL,
    postgres_port integer DEFAULT 5432 NOT NULL,
    CONSTRAINT remnawave_runtimes_execution_mode_check CHECK ((execution_mode = ANY (ARRAY['auto'::text, 'local'::text, 'agent'::text])))
);

CREATE TABLE remnawave_services (
    connection_id text NOT NULL,
    agent_id text,
    name text NOT NULL,
    state text DEFAULT 'unknown'::text NOT NULL,
    sub_state text DEFAULT ''::text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    ts timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE remnawave_user_sync (
    connection_id text NOT NULL,
    full_interval_hours integer DEFAULT 24 NOT NULL,
    partial_enabled boolean DEFAULT false NOT NULL,
    active_interval_hours integer DEFAULT 6 NOT NULL,
    total_users integer,
    active_users integer,
    total_synced_at timestamp with time zone,
    active_synced_at timestamp with time zone,
    list_synced_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    last_attempt_at timestamp with time zone,
    CONSTRAINT remnawave_user_sync_active_interval_hours_check CHECK (((active_interval_hours >= 1) AND (active_interval_hours <= 168))),
    CONSTRAINT remnawave_user_sync_active_users_check CHECK ((active_users >= 0)),
    CONSTRAINT remnawave_user_sync_full_interval_hours_check CHECK (((full_interval_hours >= 1) AND (full_interval_hours <= 168))),
    CONSTRAINT remnawave_user_sync_total_users_check CHECK ((total_users >= 0))
);

CREATE UNLOGGED TABLE remnawave_users_snapshot (
    id text NOT NULL,
    connection_id text NOT NULL,
    remnawave_user_id text NOT NULL,
    username text NOT NULL,
    status text NOT NULL,
    subscription_token_hash text,
    raw_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE search_hits (
    admin_id text NOT NULL,
    kind text NOT NULL,
    entity_id text NOT NULL,
    prefix text DEFAULT ''::text NOT NULL,
    hits integer DEFAULT 0 NOT NULL,
    last_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE security_apply_state (
    id bigint NOT NULL,
    node_id text NOT NULL,
    protection text NOT NULL,
    desired_hash text DEFAULT ''::text NOT NULL,
    applied_hash text DEFAULT ''::text NOT NULL,
    capability boolean DEFAULT false NOT NULL,
    configured boolean DEFAULT false NOT NULL,
    live boolean DEFAULT false NOT NULL,
    status text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE security_detector_status (
    id bigint NOT NULL,
    node_id text NOT NULL,
    detector_id text NOT NULL,
    status text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    required_capabilities jsonb DEFAULT '[]'::jsonb NOT NULL,
    present_capabilities jsonb DEFAULT '[]'::jsonb NOT NULL,
    last_sample_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE security_profiles (
    id text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    is_default boolean DEFAULT false NOT NULL,
    modules_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    project_id text,
    builtin_key text,
    CONSTRAINT security_profiles_builtin_key_check CHECK (((builtin_key IS NULL) OR ((builtin_key = ANY (ARRAY['minimal'::text, 'recommended'::text, 'strict'::text])) AND (project_id IS NULL))))
);

CREATE TABLE service_identities (
    id text NOT NULL,
    connection_id text NOT NULL,
    user_uuid text NOT NULL,
    user_id integer,
    short_uuid text,
    username text NOT NULL,
    identity_class text NOT NULL,
    service_role text NOT NULL,
    connection_unit_id text,
    connection_edge_id text,
    entry_node_id text,
    transit_node_id text,
    internal_squad_uuid text,
    internal_squad_name text,
    protected_from_auto_actions boolean DEFAULT true NOT NULL,
    credential_granularity text DEFAULT 'connection_unit'::text NOT NULL,
    expected_source_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    expected_usage_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE subscription_page_instances (
    id text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    engine text DEFAULT 'remnawave'::text NOT NULL,
    domain text DEFAULT ''::text NOT NULL,
    public_base_url text DEFAULT ''::text NOT NULL,
    server_ip text DEFAULT ''::text NOT NULL,
    install_method text DEFAULT ''::text NOT NULL,
    node_id text,
    ssh_host text DEFAULT ''::text NOT NULL,
    ssh_port integer DEFAULT 22 NOT NULL,
    ssh_user text DEFAULT 'root'::text NOT NULL,
    dns_mode text DEFAULT ''::text NOT NULL,
    dns_integration_id text DEFAULT ''::text NOT NULL,
    dns_verified_at timestamp with time zone,
    dns_last_error text DEFAULT ''::text NOT NULL,
    tls_mode text DEFAULT 'acme'::text NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    status_message text DEFAULT ''::text NOT NULL,
    runtime_version text DEFAULT ''::text NOT NULL,
    bootstrap_token_hash text DEFAULT ''::text NOT NULL,
    bootstrap_expires_at timestamp with time zone,
    install_started_at timestamp with time zone,
    install_output_tail text DEFAULT ''::text NOT NULL,
    enrolled_at timestamp with time zone,
    last_probe_at timestamp with time zone,
    last_probe_ok boolean DEFAULT false NOT NULL,
    last_probe_error text DEFAULT ''::text NOT NULL,
    cert_expires_at timestamp with time zone,
    cert_issuer text DEFAULT ''::text NOT NULL,
    remnawave_connection_id text,
    remnawave_link_state text DEFAULT 'unknown'::text NOT NULL,
    remnawave_link_error text DEFAULT ''::text NOT NULL,
    remnawave_checked_at timestamp with time zone,
    remnawave_observed jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    app_port integer DEFAULT 0 NOT NULL,
    project_id text,
    CONSTRAINT subscription_page_instances_dns_mode_chk CHECK ((dns_mode = ANY (ARRAY[''::text, 'cloudflare'::text, 'manual'::text]))),
    CONSTRAINT subscription_page_instances_engine_chk CHECK ((engine = 'remnawave'::text)),
    CONSTRAINT subscription_page_instances_install_method_chk CHECK ((install_method = ANY (ARRAY[''::text, 'ssh'::text, 'manual'::text, 'node'::text, 'panel'::text, 'imported'::text]))),
    CONSTRAINT subscription_page_instances_link_state_chk CHECK ((remnawave_link_state = ANY (ARRAY['unknown'::text, 'ok'::text, 'diverged'::text, 'error'::text]))),
    CONSTRAINT subscription_page_instances_status_chk CHECK ((status = ANY (ARRAY['draft'::text, 'dns_pending'::text, 'dns_ok'::text, 'installing'::text, 'awaiting_runtime'::text, 'active'::text, 'action_required'::text, 'error'::text]))),
    CONSTRAINT subscription_page_instances_tls_mode_chk CHECK ((tls_mode = ANY (ARRAY['acme'::text, 'proxy'::text])))
);

CREATE UNLOGGED TABLE synthetic_probes (
    id bigint NOT NULL,
    connection_unit_id text,
    node_id text,
    route_rule_block_id text,
    probe_level text NOT NULL,
    probe_type text NOT NULL,
    target text DEFAULT ''::text NOT NULL,
    expected_route_target text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    latency_ms integer,
    error_code text DEFAULT ''::text NOT NULL,
    error_message text DEFAULT ''::text NOT NULL,
    details_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

-- Sequences

CREATE SEQUENCE abuse_incident_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE abuse_incident_events_id_seq OWNED BY abuse_incident_events.id;

CREATE SEQUENCE abuse_signals_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE abuse_signals_id_seq OWNED BY abuse_signals.id;

CREATE SEQUENCE external_probe_results_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE external_probe_results_id_seq OWNED BY external_probe_results.id;

CREATE SEQUENCE flow_destination_failure_windows_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE flow_destination_failure_windows_id_seq OWNED BY flow_destination_failure_windows.id;

CREATE SEQUENCE node_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE node_events_id_seq OWNED BY node_events.id;

CREATE SEQUENCE node_metrics_id_seq;
ALTER SEQUENCE node_metrics_id_seq OWNED BY node_metrics.id;

CREATE SEQUENCE node_services_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE node_services_id_seq OWNED BY node_services.id;

CREATE SEQUENCE remnawave_backups_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE remnawave_backups_id_seq OWNED BY remnawave_backups.id;

CREATE SEQUENCE remnawave_metrics_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE remnawave_metrics_id_seq OWNED BY remnawave_metrics.id;

CREATE SEQUENCE security_apply_state_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE security_apply_state_id_seq OWNED BY security_apply_state.id;

CREATE SEQUENCE security_detector_status_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE security_detector_status_id_seq OWNED BY security_detector_status.id;

CREATE SEQUENCE synthetic_probes_id_seq;
ALTER SEQUENCE synthetic_probes_id_seq OWNED BY synthetic_probes.id;

ALTER TABLE ONLY abuse_incident_events ALTER COLUMN id SET DEFAULT nextval('abuse_incident_events_id_seq'::regclass);

ALTER TABLE ONLY abuse_signals ALTER COLUMN id SET DEFAULT nextval('abuse_signals_id_seq'::regclass);

ALTER TABLE ONLY external_probe_results ALTER COLUMN id SET DEFAULT nextval('external_probe_results_id_seq'::regclass);

ALTER TABLE ONLY flow_destination_failure_windows ALTER COLUMN id SET DEFAULT nextval('flow_destination_failure_windows_id_seq'::regclass);

ALTER TABLE ONLY node_events ALTER COLUMN id SET DEFAULT nextval('node_events_id_seq'::regclass);

ALTER TABLE ONLY node_metrics ALTER COLUMN id SET DEFAULT nextval('node_metrics_id_seq'::regclass);

ALTER TABLE ONLY node_services ALTER COLUMN id SET DEFAULT nextval('node_services_id_seq'::regclass);

ALTER TABLE ONLY remnawave_backups ALTER COLUMN id SET DEFAULT nextval('remnawave_backups_id_seq'::regclass);

ALTER TABLE ONLY remnawave_metrics ALTER COLUMN id SET DEFAULT nextval('remnawave_metrics_id_seq'::regclass);

ALTER TABLE ONLY security_apply_state ALTER COLUMN id SET DEFAULT nextval('security_apply_state_id_seq'::regclass);

ALTER TABLE ONLY security_detector_status ALTER COLUMN id SET DEFAULT nextval('security_detector_status_id_seq'::regclass);

ALTER TABLE ONLY synthetic_probes ALTER COLUMN id SET DEFAULT nextval('synthetic_probes_id_seq'::regclass);

-- Keys

ALTER TABLE ONLY abuse_incident_events
    ADD CONSTRAINT abuse_incident_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY abuse_incidents
    ADD CONSTRAINT abuse_incidents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY abuse_policy
    ADD CONSTRAINT abuse_policy_pkey PRIMARY KEY (id);

ALTER TABLE ONLY abuse_qos_overrides
    ADD CONSTRAINT abuse_qos_overrides_pkey PRIMARY KEY (id);

ALTER TABLE ONLY abuse_signals
    ADD CONSTRAINT abuse_signals_pkey PRIMARY KEY (id);

ALTER TABLE ONLY admin_onboarding
    ADD CONSTRAINT admin_onboarding_pkey PRIMARY KEY (admin_id);

ALTER TABLE ONLY agent_enrollment_token_targets
    ADD CONSTRAINT agent_enrollment_token_targets_pkey PRIMARY KEY (token_id, node_id);

ALTER TABLE ONLY agent_enrollment_token_targets
    ADD CONSTRAINT agent_enrollment_token_targets_token_id_allowed_ip_key UNIQUE (token_id, allowed_ip);

ALTER TABLE ONLY agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY agent_tasks
    ADD CONSTRAINT agent_tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agent_update_jobs
    ADD CONSTRAINT agent_update_jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agent_update_rollout_nodes
    ADD CONSTRAINT agent_update_rollout_nodes_pkey PRIMARY KEY (rollout_id, node_id);

ALTER TABLE ONLY agent_update_rollout_nodes
    ADD CONSTRAINT agent_update_rollout_nodes_rollout_id_ordinal_key UNIQUE (rollout_id, ordinal);

ALTER TABLE ONLY agent_update_rollouts
    ADD CONSTRAINT agent_update_rollouts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agents
    ADD CONSTRAINT agents_node_id_key UNIQUE (node_id);

ALTER TABLE ONLY agents
    ADD CONSTRAINT agents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY axottle_flow_configurator
    ADD CONSTRAINT axottle_flow_configurator_pkey PRIMARY KEY (bundle_id);

ALTER TABLE ONLY axottle_flow_presets
    ADD CONSTRAINT axottle_flow_presets_pkey PRIMARY KEY (project_id, name);

ALTER TABLE ONLY axottle_fork_xray_points
    ADD CONSTRAINT axottle_fork_xray_points_pkey PRIMARY KEY (project, flow, connection, slot);

ALTER TABLE ONLY axottle_path_history
    ADD CONSTRAINT axottle_path_history_pkey PRIMARY KEY (project_id, node_id, ts, source);

ALTER TABLE ONLY connection_bundle_nodes
    ADD CONSTRAINT connection_bundle_nodes_bundle_id_node_id_flow_role_key UNIQUE (bundle_id, node_id, flow_role);

ALTER TABLE ONLY connection_bundle_nodes
    ADD CONSTRAINT connection_bundle_nodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY connection_bundle_versions
    ADD CONSTRAINT connection_bundle_versions_bundle_id_version_number_key UNIQUE (bundle_id, version_number);

ALTER TABLE ONLY connection_bundle_versions
    ADD CONSTRAINT connection_bundle_versions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY connection_bundles
    ADD CONSTRAINT connection_bundles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY core_flow_system_squads
    ADD CONSTRAINT core_flow_system_squads_pkey PRIMARY KEY (connection_id);

ALTER TABLE ONLY core_flow_system_squads
    ADD CONSTRAINT core_flow_system_squads_squad_uuid_key UNIQUE (squad_uuid);

ALTER TABLE ONLY core_geo_clients
    ADD CONSTRAINT core_geo_clients_pkey PRIMARY KEY (project_id);

ALTER TABLE ONLY core_geo_clients
    ADD CONSTRAINT core_geo_clients_token_key UNIQUE (token);

ALTER TABLE ONLY core_geo_delivery
    ADD CONSTRAINT core_geo_delivery_pkey PRIMARY KEY (project_id);

ALTER TABLE ONLY core_geo_direct
    ADD CONSTRAINT core_geo_direct_pkey PRIMARY KEY (project_id);

ALTER TABLE ONLY core_geo_template_sync
    ADD CONSTRAINT core_geo_template_sync_pkey PRIMARY KEY (project_id);

ALTER TABLE ONLY core_status_pages
    ADD CONSTRAINT core_status_pages_pkey PRIMARY KEY (project_id);

ALTER TABLE ONLY core_status_pages
    ADD CONSTRAINT core_status_pages_slug_key UNIQUE (slug);

ALTER TABLE ONLY core_subscription_themes
    ADD CONSTRAINT core_subscription_themes_pkey PRIMARY KEY (project_id);

ALTER TABLE ONLY core_subscription_themes
    ADD CONSTRAINT core_subscription_themes_slug_key UNIQUE (slug);

ALTER TABLE ONLY decoy_site_deployments
    ADD CONSTRAINT decoy_site_deployments_pkey PRIMARY KEY (id);

ALTER TABLE ONLY decoy_site_templates
    ADD CONSTRAINT decoy_site_templates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY decoy_site_templates
    ADD CONSTRAINT decoy_site_templates_slug_key UNIQUE (slug);

ALTER TABLE ONLY egress_policy
    ADD CONSTRAINT egress_policy_pkey PRIMARY KEY (id);

ALTER TABLE ONLY external_probe_providers
    ADD CONSTRAINT external_probe_providers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY external_probe_results
    ADD CONSTRAINT external_probe_results_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_balancers
    ADD CONSTRAINT flow_balancers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_blocks
    ADD CONSTRAINT flow_blocks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_compile_plans
    ADD CONSTRAINT flow_compile_plans_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_destination_failure_windows
    ADD CONSTRAINT flow_destination_failure_wind_connection_unit_id_node_id_bl_key UNIQUE (connection_unit_id, node_id, block_id, domain, failure_class, source, bucket_start);

ALTER TABLE ONLY flow_destination_failure_windows
    ADD CONSTRAINT flow_destination_failure_windows_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_edges
    ADD CONSTRAINT flow_edges_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_generated_config_profiles
    ADD CONSTRAINT flow_generated_config_profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_generated_resources
    ADD CONSTRAINT flow_generated_resources_pkey PRIMARY KEY (id);

ALTER TABLE ONLY flow_graphs
    ADD CONSTRAINT flow_graphs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY franchise_access
    ADD CONSTRAINT franchise_access_pkey PRIMARY KEY (service, chat, slot);

ALTER TABLE ONLY franchise_claims
    ADD CONSTRAINT franchise_claims_pkey PRIMARY KEY (resource);

ALTER TABLE ONLY franchise_clients
    ADD CONSTRAINT franchise_clients_pkey PRIMARY KEY (service, chat);

ALTER TABLE ONLY franchise_events
    ADD CONSTRAINT franchise_events_pkey PRIMARY KEY (service, update_id);

ALTER TABLE ONLY franchise_history
    ADD CONSTRAINT franchise_history_pkey PRIMARY KEY (service, revision);

ALTER TABLE ONLY franchise_orders
    ADD CONSTRAINT franchise_orders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY franchise_orders
    ADD CONSTRAINT franchise_orders_service_charge_key UNIQUE (service, charge);

ALTER TABLE ONLY franchise_photos
    ADD CONSTRAINT franchise_photos_pkey PRIMARY KEY (service, source_hash);

ALTER TABLE ONLY franchise_replies
    ADD CONSTRAINT franchise_replies_pkey PRIMARY KEY (service, update_id);

ALTER TABLE ONLY franchise_services
    ADD CONSTRAINT franchise_services_bot_id_key UNIQUE (bot_id);

ALTER TABLE ONLY franchise_services
    ADD CONSTRAINT franchise_services_pkey PRIMARY KEY (id);

ALTER TABLE ONLY franchise_setup
    ADD CONSTRAINT franchise_setup_pkey PRIMARY KEY (service, connection);

ALTER TABLE ONLY geo_asset_assignments
    ADD CONSTRAINT geo_asset_assignments_pkey PRIMARY KEY (node_id, profile_id);

ALTER TABLE ONLY geo_asset_files
    ADD CONSTRAINT geo_asset_files_pkey PRIMARY KEY (id);

ALTER TABLE ONLY geo_asset_node_state
    ADD CONSTRAINT geo_asset_node_state_pkey PRIMARY KEY (node_id, file_name);

ALTER TABLE ONLY geo_asset_profiles
    ADD CONSTRAINT geo_asset_profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY geo_sets
    ADD CONSTRAINT geo_sets_pkey PRIMARY KEY (id);

ALTER TABLE ONLY geo_sets
    ADD CONSTRAINT geo_sets_profile_id_name_key UNIQUE (profile_id, name);

ALTER TABLE ONLY haproxy_park_resources
    ADD CONSTRAINT haproxy_park_resources_id_project_id_key UNIQUE (id, project_id);

ALTER TABLE ONLY haproxy_park_resources
    ADD CONSTRAINT haproxy_park_resources_pkey PRIMARY KEY (id);

ALTER TABLE ONLY haproxy_park_resources
    ADD CONSTRAINT haproxy_park_resources_project_id_kind_name_key UNIQUE (project_id, kind, name);

ALTER TABLE ONLY health_actions
    ADD CONSTRAINT health_actions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY health_endpoint_status
    ADD CONSTRAINT health_endpoint_status_pkey PRIMARY KEY (node_id, block_id, host, port);

ALTER TABLE ONLY health_incident_mutes
    ADD CONSTRAINT health_incident_mutes_pkey PRIMARY KEY (node_id, problem_key);

ALTER TABLE ONLY health_node_egress
    ADD CONSTRAINT health_node_egress_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY health_node_status_ext
    ADD CONSTRAINT health_node_status_ext_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY health_service_users
    ADD CONSTRAINT health_service_users_pkey PRIMARY KEY (connection_id);

ALTER TABLE ONLY health_unit_status
    ADD CONSTRAINT health_unit_status_pkey PRIMARY KEY (connection_unit_id);

ALTER TABLE ONLY integrations
    ADD CONSTRAINT integrations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_config_contributions
    ADD CONSTRAINT node_config_contributions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_current_status
    ADD CONSTRAINT node_current_status_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY node_domains
    ADD CONSTRAINT node_domains_node_id_domain_key UNIQUE (node_id, domain);

ALTER TABLE ONLY node_domains
    ADD CONSTRAINT node_domains_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_egress_region_checks
    ADD CONSTRAINT node_egress_region_checks_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY node_events
    ADD CONSTRAINT node_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_existing_selfsteal
    ADD CONSTRAINT node_existing_selfsteal_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY node_group_members
    ADD CONSTRAINT node_group_members_pkey PRIMARY KEY (node_id, group_id);

ALTER TABLE ONLY node_groups
    ADD CONSTRAINT node_groups_name_key UNIQUE (name);

ALTER TABLE ONLY node_groups
    ADD CONSTRAINT node_groups_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_install_recipes
    ADD CONSTRAINT node_install_recipes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_install_steps
    ADD CONSTRAINT node_install_steps_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_ips
    ADD CONSTRAINT node_ips_pkey PRIMARY KEY (node_id, ip);

ALTER TABLE ONLY node_metrics_latest
    ADD CONSTRAINT node_metrics_latest_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY node_metrics
    ADD CONSTRAINT node_metrics_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_netaddr_state
    ADD CONSTRAINT node_netaddr_state_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY node_network_state
    ADD CONSTRAINT node_network_state_pkey PRIMARY KEY (node_id);

ALTER TABLE ONLY node_services
    ADD CONSTRAINT node_services_node_id_name_key UNIQUE (node_id, name);

ALTER TABLE ONLY node_services
    ADD CONSTRAINT node_services_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_suppressions
    ADD CONSTRAINT node_suppressions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY proxy_park_groups
    ADD CONSTRAINT proxy_park_groups_pkey PRIMARY KEY (id);

ALTER TABLE ONLY proxy_park_groups
    ADD CONSTRAINT proxy_park_groups_project_id_name_key UNIQUE (project_id, name);

ALTER TABLE ONLY proxy_park_items
    ADD CONSTRAINT proxy_park_items_pkey PRIMARY KEY (id);

ALTER TABLE ONLY proxy_park_items
    ADD CONSTRAINT proxy_park_items_project_id_address_port_proxy_type_key UNIQUE (project_id, address, port, proxy_type);

ALTER TABLE ONLY remnawave_backup_profiles
    ADD CONSTRAINT remnawave_backup_profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_backups
    ADD CONSTRAINT remnawave_backups_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_connections
    ADD CONSTRAINT remnawave_connections_id_project UNIQUE (id, project_id);

ALTER TABLE ONLY remnawave_connections
    ADD CONSTRAINT remnawave_connections_one_per_project UNIQUE (project_id);

ALTER TABLE ONLY remnawave_connections
    ADD CONSTRAINT remnawave_connections_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_database_setups
    ADD CONSTRAINT remnawave_database_setups_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_hosts_snapshot
    ADD CONSTRAINT remnawave_hosts_snapshot_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_metrics
    ADD CONSTRAINT remnawave_metrics_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_nodes_snapshot
    ADD CONSTRAINT remnawave_nodes_snapshot_pkey PRIMARY KEY (id);

ALTER TABLE ONLY remnawave_runtimes
    ADD CONSTRAINT remnawave_runtimes_pkey PRIMARY KEY (connection_id);

ALTER TABLE ONLY remnawave_services
    ADD CONSTRAINT remnawave_services_pkey PRIMARY KEY (connection_id, name);

ALTER TABLE ONLY remnawave_user_sync
    ADD CONSTRAINT remnawave_user_sync_pkey PRIMARY KEY (connection_id);

ALTER TABLE ONLY remnawave_users_snapshot
    ADD CONSTRAINT remnawave_users_snapshot_pkey PRIMARY KEY (id);

ALTER TABLE ONLY search_hits
    ADD CONSTRAINT search_hits_pkey PRIMARY KEY (admin_id, kind, entity_id, prefix);

ALTER TABLE ONLY security_apply_state
    ADD CONSTRAINT security_apply_state_node_id_protection_key UNIQUE (node_id, protection);

ALTER TABLE ONLY security_apply_state
    ADD CONSTRAINT security_apply_state_pkey PRIMARY KEY (id);

ALTER TABLE ONLY security_detector_status
    ADD CONSTRAINT security_detector_status_node_id_detector_id_key UNIQUE (node_id, detector_id);

ALTER TABLE ONLY security_detector_status
    ADD CONSTRAINT security_detector_status_pkey PRIMARY KEY (id);

ALTER TABLE ONLY security_profiles
    ADD CONSTRAINT security_profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY service_identities
    ADD CONSTRAINT service_identities_connection_id_user_uuid_key UNIQUE (connection_id, user_uuid);

ALTER TABLE ONLY service_identities
    ADD CONSTRAINT service_identities_pkey PRIMARY KEY (id);

ALTER TABLE ONLY subscription_page_instances
    ADD CONSTRAINT subscription_page_instances_pkey PRIMARY KEY (id);

ALTER TABLE ONLY synthetic_probes
    ADD CONSTRAINT synthetic_probes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY node_config_contributions
    ADD CONSTRAINT uq_node_config_contribution UNIQUE (node_id, bundle_id, profile_role);

-- Indexes

CREATE INDEX axottle_fork_rw_node_lookup ON remnawave_nodes_snapshot USING btree (remnawave_node_id, connection_id) INCLUDE (status);

CREATE INDEX axottle_path_age ON axottle_path_history USING btree (ts);

CREATE UNIQUE INDEX franchise_once_trial ON franchise_orders USING btree (service, chat) WHERE (currency = 'TRIAL'::text);

CREATE INDEX franchise_order_list ON franchise_orders USING btree (service, chat, created_at);

CREATE INDEX franchise_project ON franchise_services USING btree (project_id);

CREATE INDEX franchise_reply_due ON franchise_replies USING btree (due);

CREATE UNIQUE INDEX geo_file_workspace_identity ON geo_asset_files USING btree (project_id, name, sha256) NULLS NOT DISTINCT;

CREATE UNIQUE INDEX geo_profile_workspace_name ON geo_asset_profiles USING btree (project_id, name) NULLS NOT DISTINCT;

CREATE UNIQUE INDEX haproxy_park_instance_node ON haproxy_park_resources USING btree (node_id) WHERE (kind = 'instance'::text);

CREATE INDEX haproxy_park_project ON haproxy_park_resources USING btree (project_id, kind, name);

CREATE INDEX idx_abuse_incident_events_incident ON abuse_incident_events USING btree (incident_id, at DESC);

CREATE INDEX idx_abuse_incidents_node ON abuse_incidents USING btree (node_id, opened_at DESC);

CREATE INDEX idx_abuse_incidents_open ON abuse_incidents USING btree (opened_at DESC);

CREATE INDEX idx_abuse_incidents_status_sev ON abuse_incidents USING btree (status, severity);

CREATE INDEX idx_abuse_incidents_user ON abuse_incidents USING btree (user_uuid, opened_at DESC);

CREATE UNIQUE INDEX idx_abuse_qos_overrides_active ON abuse_qos_overrides USING btree (user_uuid, node_id) WHERE (state = 'active'::text);

CREATE INDEX idx_abuse_qos_overrides_expires ON abuse_qos_overrides USING btree (expires_at) WHERE (state = 'active'::text);

CREATE INDEX idx_abuse_qos_overrides_state ON abuse_qos_overrides USING btree (state);

CREATE INDEX idx_abuse_qos_overrides_user ON abuse_qos_overrides USING btree (user_uuid, created_at DESC);

CREATE INDEX idx_abuse_signals_detected ON abuse_signals USING btree (detected_at DESC);

CREATE INDEX idx_abuse_signals_incident ON abuse_signals USING btree (incident_id);

CREATE INDEX idx_abuse_signals_node ON abuse_signals USING btree (node_id, detected_at DESC);

CREATE INDEX idx_abuse_signals_user ON abuse_signals USING btree (user_uuid, detected_at DESC);

CREATE INDEX idx_agent_enrollment_targets_open ON agent_enrollment_token_targets USING btree (token_id, allowed_ip) WHERE (claimed_at IS NULL);

CREATE UNIQUE INDEX idx_agent_enrollment_targets_token_hash ON agent_enrollment_token_targets USING btree (enrollment_token_hash) WHERE (enrollment_token_hash IS NOT NULL);

CREATE INDEX idx_agent_enrollment_tokens_project ON agent_enrollment_tokens USING btree (project_id, created_at DESC) WHERE (token_kind = 'fleet'::text);

CREATE INDEX idx_agent_tasks_created ON agent_tasks USING btree (created_at DESC);

CREATE INDEX idx_agent_tasks_node ON agent_tasks USING btree (node_id);

CREATE INDEX idx_agent_tasks_pending ON agent_tasks USING btree (node_id, status) WHERE (status = ANY (ARRAY['pending'::text, 'leased'::text]));

CREATE INDEX idx_agent_tasks_remnawave_conn ON agent_tasks USING btree (remnawave_connection_id) WHERE (remnawave_connection_id IS NOT NULL);

CREATE INDEX idx_agent_tasks_remnawave_pending ON agent_tasks USING btree (remnawave_connection_id, status) WHERE ((remnawave_connection_id IS NOT NULL) AND (status = ANY (ARRAY['pending'::text, 'leased'::text])));

CREATE INDEX idx_agent_update_jobs_bulk ON agent_update_jobs USING btree (bulk_id) WHERE (bulk_id IS NOT NULL);

CREATE INDEX idx_agent_update_jobs_node ON agent_update_jobs USING btree (node_id, created_at DESC);

CREATE INDEX idx_agent_update_jobs_status ON agent_update_jobs USING btree (status, updated_at DESC);

CREATE INDEX idx_agent_update_rollout_nodes_dispatch ON agent_update_rollout_nodes USING btree (rollout_id, status, ordinal);

CREATE UNIQUE INDEX idx_agent_update_rollout_nodes_job ON agent_update_rollout_nodes USING btree (job_id) WHERE (job_id IS NOT NULL);

CREATE INDEX idx_agent_update_rollouts_active ON agent_update_rollouts USING btree (status, updated_at) WHERE (status = ANY (ARRAY['canary'::text, 'rolling'::text, 'stopping'::text]));

CREATE INDEX idx_agents_heartbeat ON agents USING btree (last_heartbeat_at DESC);

CREATE INDEX idx_agents_node ON agents USING btree (node_id);

CREATE UNIQUE INDEX idx_agents_remnawave_connection ON agents USING btree (remnawave_connection_id) WHERE ((role = 'remnawave'::text) AND (remnawave_connection_id IS NOT NULL));

CREATE INDEX idx_agents_role ON agents USING btree (role);

CREATE INDEX idx_agents_status ON agents USING btree (status);

CREATE INDEX idx_agents_token_hash ON agents USING btree (auth_token_hash);

CREATE INDEX idx_backup_profiles_connection ON remnawave_backup_profiles USING btree (connection_id);

CREATE INDEX idx_backups_profile ON remnawave_backups USING btree (profile_id);

CREATE INDEX idx_backups_status ON remnawave_backups USING btree (status);

CREATE INDEX idx_bundle_nodes_bundle ON connection_bundle_nodes USING btree (bundle_id);

CREATE INDEX idx_bundle_nodes_node ON connection_bundle_nodes USING btree (node_id);

CREATE INDEX idx_bundle_nodes_role ON connection_bundle_nodes USING btree (bundle_id, flow_role);

CREATE INDEX idx_bundle_versions_bundle ON connection_bundle_versions USING btree (bundle_id, version_number DESC);

CREATE INDEX idx_bundle_versions_type ON connection_bundle_versions USING btree (bundle_id, version_type);

CREATE INDEX idx_connection_bundles_ownership ON connection_bundles USING btree (ownership);

CREATE INDEX idx_connection_bundles_project ON connection_bundles USING btree (project_id);

CREATE INDEX idx_connection_bundles_status ON connection_bundles USING btree (status);

CREATE INDEX idx_decoy_deployments_gateway ON decoy_site_deployments USING btree (gateway_id) WHERE (gateway_id IS NOT NULL);

CREATE INDEX idx_decoy_deployments_host ON decoy_site_deployments USING btree (host_id) WHERE (host_id IS NOT NULL);

CREATE INDEX idx_decoy_deployments_node ON decoy_site_deployments USING btree (node_id) WHERE (node_id IS NOT NULL);

CREATE INDEX idx_decoy_deployments_status ON decoy_site_deployments USING btree (deploy_status);

CREATE INDEX idx_decoy_deployments_template ON decoy_site_deployments USING btree (template_id);

CREATE INDEX idx_decoy_deployments_unit ON decoy_site_deployments USING btree (connection_unit_id) WHERE (connection_unit_id IS NOT NULL);

CREATE INDEX idx_decoy_site_templates_status ON decoy_site_templates USING btree (status);

CREATE INDEX idx_enroll_tokens_hash ON agent_enrollment_tokens USING btree (token_hash);

CREATE INDEX idx_enroll_tokens_node ON agent_enrollment_tokens USING btree (node_id);

CREATE INDEX idx_enroll_tokens_unused ON agent_enrollment_tokens USING btree (used_at) WHERE (used_at IS NULL);

CREATE INDEX idx_external_probe_results_entry_block ON external_probe_results USING btree (entry_block_id, checked_at DESC) WHERE (entry_block_id IS NOT NULL);

CREATE INDEX idx_external_probe_results_node ON external_probe_results USING btree (node_id, checked_at DESC) WHERE (node_id IS NOT NULL);

CREATE INDEX idx_external_probe_results_provider ON external_probe_results USING btree (provider_id, checked_at DESC);

CREATE INDEX idx_external_probe_results_unit ON external_probe_results USING btree (connection_unit_id, checked_at DESC);

CREATE INDEX idx_flow_balancers_node_group ON flow_balancers USING btree (node_group_id, name, id);

CREATE INDEX idx_flow_balancers_project ON flow_balancers USING btree (project_id);

CREATE INDEX idx_flow_blocks_bundle ON flow_blocks USING btree (bundle_id);

CREATE INDEX idx_flow_blocks_graph ON flow_blocks USING btree (graph_id);

CREATE INDEX idx_flow_blocks_proxy_park_item ON flow_blocks USING btree (((data_json ->> 'proxy_park_item_id'::text))) WHERE ((type = 'external_proxy'::text) AND (data_json ? 'proxy_park_item_id'::text));

CREATE INDEX idx_flow_blocks_type ON flow_blocks USING btree (graph_id, type);

CREATE INDEX idx_flow_compile_plans_bundle ON flow_compile_plans USING btree (bundle_id);

CREATE INDEX idx_flow_compile_plans_bundle_created ON flow_compile_plans USING btree (bundle_id, created_at DESC);

CREATE INDEX idx_flow_compile_plans_version ON flow_compile_plans USING btree (version_id);

CREATE INDEX idx_flow_destination_failures_domain_time ON flow_destination_failure_windows USING btree (domain, bucket_start DESC);

CREATE INDEX idx_flow_destination_failures_node_time ON flow_destination_failure_windows USING btree (node_id, bucket_start DESC);

CREATE INDEX idx_flow_destination_failures_unit_time ON flow_destination_failure_windows USING btree (connection_unit_id, bucket_start DESC);

CREATE INDEX idx_flow_edges_graph ON flow_edges USING btree (graph_id);

CREATE INDEX idx_flow_edges_source ON flow_edges USING btree (source_block_id);

CREATE INDEX idx_flow_edges_target ON flow_edges USING btree (target_block_id);

CREATE INDEX idx_flow_gen_profiles_bundle ON flow_generated_config_profiles USING btree (bundle_id);

CREATE INDEX idx_flow_gen_profiles_role ON flow_generated_config_profiles USING btree (bundle_id, config_role);

CREATE INDEX idx_flow_gen_resources_bundle ON flow_generated_resources USING btree (bundle_id);

CREATE INDEX idx_flow_gen_resources_type ON flow_generated_resources USING btree (resource_type);

CREATE INDEX idx_flow_gen_resources_version ON flow_generated_resources USING btree (version_id);

CREATE INDEX idx_flow_graphs_bundle ON flow_graphs USING btree (bundle_id);

CREATE INDEX idx_geo_asset_assignments_profile ON geo_asset_assignments USING btree (profile_id);

CREATE INDEX idx_geo_asset_files_name ON geo_asset_files USING btree (name);

CREATE INDEX idx_geo_asset_files_workspace ON geo_asset_files USING btree (project_id);

CREATE INDEX idx_geo_asset_node_state_node ON geo_asset_node_state USING btree (node_id);

CREATE INDEX idx_geo_asset_profiles_workspace ON geo_asset_profiles USING btree (project_id);

CREATE INDEX idx_geo_sets_file ON geo_sets USING btree (file_id);

CREATE INDEX idx_geo_sets_profile ON geo_sets USING btree (profile_id);

CREATE INDEX idx_health_actions_status ON health_actions USING btree (status, created_at DESC);

CREATE INDEX idx_health_actions_target ON health_actions USING btree (target_type, target_id, status);

CREATE INDEX idx_health_endpoint_node ON health_endpoint_status USING btree (node_id);

CREATE INDEX idx_health_endpoint_status ON health_endpoint_status USING btree (status);

CREATE INDEX idx_health_endpoint_unit ON health_endpoint_status USING btree (connection_unit_id) WHERE (connection_unit_id IS NOT NULL);

CREATE INDEX idx_health_node_egress_verdict ON health_node_egress USING btree (verdict);

CREATE INDEX idx_health_service_users_status ON health_service_users USING btree (provision_status);

CREATE INDEX idx_health_unit_status_status ON health_unit_status USING btree (overall_status);

CREATE INDEX idx_integrations_workspace ON integrations USING btree (project_id);

CREATE INDEX idx_integrations_zone ON integrations USING btree (zone_id) WHERE (zone_id IS NOT NULL);

CREATE INDEX idx_node_config_contributions_bundle ON node_config_contributions USING btree (bundle_id, status);

CREATE INDEX idx_node_config_contributions_node ON node_config_contributions USING btree (node_id, status);

CREATE INDEX idx_node_events_created ON node_events USING btree (created_at DESC);

CREATE INDEX idx_node_events_kind ON node_events USING btree (kind);

CREATE INDEX idx_node_events_node ON node_events USING btree (node_id, created_at DESC);

CREATE INDEX idx_node_group_members_group ON node_group_members USING btree (group_id);

CREATE INDEX idx_node_group_members_node ON node_group_members USING btree (node_id);

CREATE INDEX idx_node_group_members_selection ON node_group_members USING btree (group_id, enabled, drained, priority, node_id);

CREATE INDEX idx_node_groups_project ON node_groups USING btree (project_id);

CREATE UNIQUE INDEX idx_node_ips_active_role ON node_ips USING btree (node_id, role, family) WHERE ((NOT standby) AND (role = ANY (ARRAY['in'::text, 'out'::text, 'both'::text])));

CREATE INDEX idx_node_ips_missing ON node_ips USING btree (node_id) WHERE (NOT present);

CREATE INDEX idx_node_ips_node ON node_ips USING btree (node_id);

CREATE UNIQUE INDEX idx_node_ips_routing_table ON node_ips USING btree (node_id, routing_table) WHERE (routing_table <> 0);

CREATE INDEX idx_node_metrics_node_ts ON node_metrics USING btree (node_id, ts DESC);

CREATE INDEX idx_node_metrics_ts ON node_metrics USING btree (ts DESC);

CREATE INDEX idx_node_netaddr_state_status ON node_netaddr_state USING btree (status) WHERE (status <> 'applied'::text);

CREATE INDEX idx_node_services_node ON node_services USING btree (node_id);

CREATE UNIQUE INDEX idx_node_suppressions_active ON node_suppressions USING btree (node_id) WHERE (state = 'active'::text);

CREATE INDEX idx_node_suppressions_expires ON node_suppressions USING btree (expires_at) WHERE (state = 'active'::text);

CREATE INDEX idx_node_suppressions_node ON node_suppressions USING btree (node_id, created_at DESC);

CREATE INDEX idx_node_suppressions_state ON node_suppressions USING btree (state);

CREATE INDEX idx_nodes_connection ON nodes USING btree (connection_id);

CREATE INDEX idx_nodes_country_code ON nodes USING btree (country_code);

CREATE INDEX idx_nodes_management_mode ON nodes USING btree (management_mode);

CREATE INDEX idx_nodes_node_type ON nodes USING btree (node_type);

CREATE INDEX idx_nodes_project ON nodes USING btree (project_id);

CREATE INDEX idx_nodes_provisioning ON nodes USING btree (provisioning_mode);

CREATE INDEX idx_nodes_remnawave ON nodes USING btree (remnawave_node_id);

CREATE UNIQUE INDEX idx_nodes_remnawave_node_id_active ON nodes USING btree (remnawave_node_id) WHERE (status <> 'removed'::text);

CREATE INDEX idx_nodes_runtime_mode ON nodes USING btree (runtime_mode);

CREATE INDEX idx_nodes_source ON nodes USING btree (source);

CREATE INDEX idx_nodes_status ON nodes USING btree (status);

CREATE INDEX idx_nodes_traffic_status ON nodes USING btree (traffic_status);

CREATE INDEX idx_provider_node_accounts ON nodes USING btree (provider_account_id) WHERE (provider_account_id <> ''::text);

CREATE UNIQUE INDEX idx_provider_recipe_once ON node_install_recipes USING btree (node_id, created_by) WHERE (created_by ~~ 'provider:%'::text);

CREATE INDEX idx_proxy_park_groups_project ON proxy_park_groups USING btree (project_id, sort_order, name);

CREATE INDEX idx_proxy_park_items_group ON proxy_park_items USING btree (group_id);

CREATE INDEX idx_proxy_park_items_project ON proxy_park_items USING btree (project_id, archived_at, enabled, health_status);

CREATE INDEX idx_recipes_node_id ON node_install_recipes USING btree (node_id);

CREATE INDEX idx_recipes_status ON node_install_recipes USING btree (status);

CREATE INDEX idx_remnawave_backups_agent_task ON remnawave_backups USING btree (agent_task_id) WHERE (agent_task_id IS NOT NULL);

CREATE INDEX idx_remnawave_metrics_connection_ts ON remnawave_metrics USING btree (connection_id, ts DESC);

CREATE INDEX idx_rw_hosts_connection ON remnawave_hosts_snapshot USING btree (connection_id);

CREATE INDEX idx_rw_nodes_connection ON remnawave_nodes_snapshot USING btree (connection_id);

CREATE INDEX idx_rw_presentation_short_uuid ON remnawave_users_snapshot USING btree (connection_id, ((raw_json ->> 'shortUuid'::text))) WHERE ((raw_json ->> 'shortUuid'::text) IS NOT NULL);

CREATE INDEX idx_rw_users_connection ON remnawave_users_snapshot USING btree (connection_id);

CREATE INDEX idx_rw_users_token_hash ON remnawave_users_snapshot USING btree (subscription_token_hash);

CREATE INDEX idx_search_hits_lookup ON search_hits USING btree (admin_id, prefix);

CREATE INDEX idx_security_apply_state_drift ON security_apply_state USING btree (node_id) WHERE (desired_hash <> applied_hash);

CREATE INDEX idx_security_apply_state_status ON security_apply_state USING btree (status);

CREATE INDEX idx_security_detector_status_node ON security_detector_status USING btree (node_id);

CREATE INDEX idx_security_detector_status_status ON security_detector_status USING btree (status);

CREATE INDEX idx_security_profiles_workspace ON security_profiles USING btree (project_id);

CREATE INDEX idx_service_identities_role ON service_identities USING btree (service_role, status);

CREATE INDEX idx_service_identities_unit ON service_identities USING btree (connection_unit_id);

CREATE INDEX idx_service_identities_user_uuid ON service_identities USING btree (user_uuid) WHERE (status = 'active'::text);

CREATE INDEX idx_steps_recipe_id ON node_install_steps USING btree (recipe_id, step_order);

CREATE UNIQUE INDEX idx_subscription_page_instances_domain ON subscription_page_instances USING btree (domain) WHERE (domain <> ''::text);

CREATE INDEX idx_subscription_page_instances_node ON subscription_page_instances USING btree (node_id) WHERE (node_id IS NOT NULL);

CREATE INDEX idx_subscription_page_instances_workspace ON subscription_page_instances USING btree (project_id);

CREATE INDEX idx_synthetic_probes_level ON synthetic_probes USING btree (probe_level, status);

CREATE INDEX idx_synthetic_probes_node ON synthetic_probes USING btree (node_id, checked_at DESC);

CREATE INDEX idx_synthetic_probes_route ON synthetic_probes USING btree (route_rule_block_id, checked_at DESC);

CREATE INDEX idx_synthetic_probes_unit ON synthetic_probes USING btree (connection_unit_id, checked_at DESC);

CREATE UNIQUE INDEX nodes_id_project_identity ON nodes USING btree (id, project_id);

CREATE UNIQUE INDEX remnawave_database_setup_active ON remnawave_database_setups USING btree (connection_id) WHERE (status <> ALL (ARRAY['connected'::text, 'cancelled'::text]));

CREATE UNIQUE INDEX security_profiles_builtin_key_unique ON security_profiles USING btree (builtin_key);

-- References

ALTER TABLE agent_enrollment_token_targets
    ADD CONSTRAINT agent_enrollment_targets_ssh_port_check CHECK (((ssh_port >= 1) AND (ssh_port <= 65535))) NOT VALID;

ALTER TABLE agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_kind_check CHECK ((token_kind = ANY (ARRAY['single'::text, 'fleet'::text, 'cloud_init'::text]))) NOT VALID;

ALTER TABLE agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_scope_check CHECK ((enrollment_scope = ANY (ARRAY['known_ips'::text, 'all_targets'::text]))) NOT VALID;

ALTER TABLE ONLY abuse_incident_events
    ADD CONSTRAINT abuse_incident_events_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES abuse_incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY abuse_incidents
    ADD CONSTRAINT abuse_incidents_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE SET NULL;

ALTER TABLE ONLY abuse_incidents
    ADD CONSTRAINT abuse_incidents_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY abuse_qos_overrides
    ADD CONSTRAINT abuse_qos_overrides_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES abuse_incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY abuse_qos_overrides
    ADD CONSTRAINT abuse_qos_overrides_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY abuse_signals
    ADD CONSTRAINT abuse_signals_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE SET NULL;

ALTER TABLE ONLY abuse_signals
    ADD CONSTRAINT abuse_signals_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES abuse_incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY abuse_signals
    ADD CONSTRAINT abuse_signals_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY admin_onboarding
    ADD CONSTRAINT admin_onboarding_admin_id_fkey FOREIGN KEY (admin_id) REFERENCES admins(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_enrollment_token_targets
    ADD CONSTRAINT agent_enrollment_token_targets_claimed_by_agent_fkey FOREIGN KEY (claimed_by_agent) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY agent_enrollment_token_targets
    ADD CONSTRAINT agent_enrollment_token_targets_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_enrollment_token_targets
    ADD CONSTRAINT agent_enrollment_token_targets_token_id_fkey FOREIGN KEY (token_id) REFERENCES agent_enrollment_tokens(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_enrollment_tokens
    ADD CONSTRAINT agent_enrollment_tokens_remnawave_connection_id_fkey FOREIGN KEY (remnawave_connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_tasks
    ADD CONSTRAINT agent_tasks_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY agent_tasks
    ADD CONSTRAINT agent_tasks_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_tasks
    ADD CONSTRAINT agent_tasks_remnawave_connection_id_fkey FOREIGN KEY (remnawave_connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_update_jobs
    ADD CONSTRAINT agent_update_jobs_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_update_jobs
    ADD CONSTRAINT agent_update_jobs_task_id_fkey FOREIGN KEY (task_id) REFERENCES agent_tasks(id) ON DELETE SET NULL;

ALTER TABLE ONLY agent_update_rollout_nodes
    ADD CONSTRAINT agent_update_rollout_nodes_job_id_fkey FOREIGN KEY (job_id) REFERENCES agent_update_jobs(id) ON DELETE SET NULL;

ALTER TABLE ONLY agent_update_rollout_nodes
    ADD CONSTRAINT agent_update_rollout_nodes_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_update_rollout_nodes
    ADD CONSTRAINT agent_update_rollout_nodes_rollout_id_fkey FOREIGN KEY (rollout_id) REFERENCES agent_update_rollouts(id) ON DELETE CASCADE;

ALTER TABLE ONLY agents
    ADD CONSTRAINT agents_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY agents
    ADD CONSTRAINT agents_remnawave_connection_id_fkey FOREIGN KEY (remnawave_connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY axottle_fork_xray_points
    ADD CONSTRAINT axottle_fork_xray_points_connection_fkey FOREIGN KEY (connection) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY axottle_fork_xray_points
    ADD CONSTRAINT axottle_fork_xray_points_flow_fkey FOREIGN KEY (flow) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY connection_bundle_nodes
    ADD CONSTRAINT connection_bundle_nodes_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY connection_bundle_nodes
    ADD CONSTRAINT connection_bundle_nodes_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY connection_bundle_versions
    ADD CONSTRAINT connection_bundle_versions_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY connection_bundles
    ADD CONSTRAINT connection_bundles_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY core_flow_system_squads
    ADD CONSTRAINT core_flow_system_squads_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_flow_system_squads
    ADD CONSTRAINT core_flow_system_squads_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_geo_clients
    ADD CONSTRAINT core_geo_clients_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_geo_delivery
    ADD CONSTRAINT core_geo_delivery_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_geo_direct
    ADD CONSTRAINT core_geo_direct_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_geo_template_sync
    ADD CONSTRAINT core_geo_template_sync_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_status_pages
    ADD CONSTRAINT core_status_pages_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY core_subscription_themes
    ADD CONSTRAINT core_subscription_themes_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY decoy_site_deployments
    ADD CONSTRAINT decoy_site_deployments_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY decoy_site_deployments
    ADD CONSTRAINT decoy_site_deployments_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY decoy_site_deployments
    ADD CONSTRAINT decoy_site_deployments_template_id_fkey FOREIGN KEY (template_id) REFERENCES decoy_site_templates(id) ON DELETE RESTRICT;

ALTER TABLE ONLY external_probe_results
    ADD CONSTRAINT external_probe_results_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY external_probe_results
    ADD CONSTRAINT external_probe_results_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY external_probe_results
    ADD CONSTRAINT external_probe_results_provider_id_fkey FOREIGN KEY (provider_id) REFERENCES external_probe_providers(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_balancers
    ADD CONSTRAINT flow_balancers_node_group_id_fkey FOREIGN KEY (node_group_id) REFERENCES node_groups(id) ON DELETE RESTRICT;

ALTER TABLE ONLY flow_balancers
    ADD CONSTRAINT flow_balancers_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY flow_blocks
    ADD CONSTRAINT flow_blocks_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_blocks
    ADD CONSTRAINT flow_blocks_graph_id_fkey FOREIGN KEY (graph_id) REFERENCES flow_graphs(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_blocks
    ADD CONSTRAINT flow_blocks_node_domain_id_fkey FOREIGN KEY (node_domain_id) REFERENCES node_domains(id) ON DELETE RESTRICT;

ALTER TABLE ONLY flow_compile_plans
    ADD CONSTRAINT flow_compile_plans_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_compile_plans
    ADD CONSTRAINT flow_compile_plans_version_id_fkey FOREIGN KEY (version_id) REFERENCES connection_bundle_versions(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_destination_failure_windows
    ADD CONSTRAINT flow_destination_failure_windows_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_destination_failure_windows
    ADD CONSTRAINT flow_destination_failure_windows_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_edges
    ADD CONSTRAINT flow_edges_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_edges
    ADD CONSTRAINT flow_edges_graph_id_fkey FOREIGN KEY (graph_id) REFERENCES flow_graphs(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_edges
    ADD CONSTRAINT flow_edges_source_block_id_fkey FOREIGN KEY (source_block_id) REFERENCES flow_blocks(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_edges
    ADD CONSTRAINT flow_edges_target_block_id_fkey FOREIGN KEY (target_block_id) REFERENCES flow_blocks(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_generated_config_profiles
    ADD CONSTRAINT flow_generated_config_profiles_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_generated_resources
    ADD CONSTRAINT flow_generated_resources_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_generated_resources
    ADD CONSTRAINT flow_generated_resources_version_id_fkey FOREIGN KEY (version_id) REFERENCES connection_bundle_versions(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_graphs
    ADD CONSTRAINT flow_graphs_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY flow_graphs
    ADD CONSTRAINT flow_graphs_version_id_fkey FOREIGN KEY (version_id) REFERENCES connection_bundle_versions(id) ON DELETE SET NULL;

ALTER TABLE ONLY franchise_access
    ADD CONSTRAINT franchise_access_service_chat_fkey FOREIGN KEY (service, chat) REFERENCES franchise_clients(service, chat) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_claims
    ADD CONSTRAINT franchise_claims_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_clients
    ADD CONSTRAINT franchise_clients_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_events
    ADD CONSTRAINT franchise_events_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_history
    ADD CONSTRAINT franchise_history_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_orders
    ADD CONSTRAINT franchise_orders_service_chat_fkey FOREIGN KEY (service, chat) REFERENCES franchise_clients(service, chat) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_photos
    ADD CONSTRAINT franchise_photos_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_replies
    ADD CONSTRAINT franchise_replies_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_services
    ADD CONSTRAINT franchise_services_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY franchise_setup
    ADD CONSTRAINT franchise_setup_service_fkey FOREIGN KEY (service) REFERENCES franchise_services(id) ON DELETE CASCADE;

ALTER TABLE ONLY geo_asset_assignments
    ADD CONSTRAINT geo_asset_assignments_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY geo_asset_assignments
    ADD CONSTRAINT geo_asset_assignments_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES geo_asset_profiles(id) ON DELETE CASCADE;

ALTER TABLE ONLY geo_asset_files
    ADD CONSTRAINT geo_asset_files_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY geo_asset_node_state
    ADD CONSTRAINT geo_asset_node_state_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY geo_asset_profiles
    ADD CONSTRAINT geo_asset_profiles_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY geo_sets
    ADD CONSTRAINT geo_sets_file_id_fkey FOREIGN KEY (file_id) REFERENCES geo_asset_files(id) ON DELETE SET NULL;

ALTER TABLE ONLY geo_sets
    ADD CONSTRAINT geo_sets_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES geo_asset_profiles(id) ON DELETE CASCADE;

ALTER TABLE ONLY haproxy_park_resources
    ADD CONSTRAINT haproxy_park_resources_node_id_project_id_fkey FOREIGN KEY (node_id, project_id) REFERENCES nodes(id, project_id) ON DELETE RESTRICT;

ALTER TABLE ONLY haproxy_park_resources
    ADD CONSTRAINT haproxy_park_resources_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY health_endpoint_status
    ADD CONSTRAINT health_endpoint_status_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY health_incident_mutes
    ADD CONSTRAINT health_incident_mutes_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY health_node_egress
    ADD CONSTRAINT health_node_egress_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY health_node_status_ext
    ADD CONSTRAINT health_node_status_ext_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY health_service_users
    ADD CONSTRAINT health_service_users_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY health_unit_status
    ADD CONSTRAINT health_unit_status_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY integrations
    ADD CONSTRAINT integrations_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY node_config_contributions
    ADD CONSTRAINT node_config_contributions_bundle_id_fkey FOREIGN KEY (bundle_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_config_contributions
    ADD CONSTRAINT node_config_contributions_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_config_contributions
    ADD CONSTRAINT node_config_contributions_version_id_fkey FOREIGN KEY (version_id) REFERENCES connection_bundle_versions(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_current_status
    ADD CONSTRAINT node_current_status_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_domains
    ADD CONSTRAINT node_domains_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_events
    ADD CONSTRAINT node_events_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY node_events
    ADD CONSTRAINT node_events_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_existing_selfsteal
    ADD CONSTRAINT node_existing_selfsteal_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_group_members
    ADD CONSTRAINT node_group_members_group_id_fkey FOREIGN KEY (group_id) REFERENCES node_groups(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_group_members
    ADD CONSTRAINT node_group_members_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_groups
    ADD CONSTRAINT node_groups_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY node_install_recipes
    ADD CONSTRAINT node_install_recipes_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_install_steps
    ADD CONSTRAINT node_install_steps_recipe_id_fkey FOREIGN KEY (recipe_id) REFERENCES node_install_recipes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_ips
    ADD CONSTRAINT node_ips_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_metrics
    ADD CONSTRAINT node_metrics_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY node_metrics_latest
    ADD CONSTRAINT node_metrics_latest_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_metrics
    ADD CONSTRAINT node_metrics_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_netaddr_state
    ADD CONSTRAINT node_netaddr_state_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_network_state
    ADD CONSTRAINT node_network_state_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_services
    ADD CONSTRAINT node_services_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY node_services
    ADD CONSTRAINT node_services_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY node_suppressions
    ADD CONSTRAINT node_suppressions_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE SET NULL;

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_connection_project FOREIGN KEY (connection_id, project_id) REFERENCES remnawave_connections(id, project_id) ON DELETE SET NULL (connection_id);

ALTER TABLE ONLY nodes
    ADD CONSTRAINT nodes_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY proxy_park_groups
    ADD CONSTRAINT proxy_park_groups_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY proxy_park_items
    ADD CONSTRAINT proxy_park_items_credential_secret_id_fkey FOREIGN KEY (credential_secret_id) REFERENCES secrets(id) ON DELETE RESTRICT;

ALTER TABLE ONLY proxy_park_items
    ADD CONSTRAINT proxy_park_items_group_id_fkey FOREIGN KEY (group_id) REFERENCES proxy_park_groups(id) ON DELETE SET NULL;

ALTER TABLE ONLY proxy_park_items
    ADD CONSTRAINT proxy_park_items_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_backup_profiles
    ADD CONSTRAINT remnawave_backup_profiles_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_backups
    ADD CONSTRAINT remnawave_backups_agent_task_id_fkey FOREIGN KEY (agent_task_id) REFERENCES agent_tasks(id) ON DELETE SET NULL;

ALTER TABLE ONLY remnawave_backups
    ADD CONSTRAINT remnawave_backups_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES remnawave_backup_profiles(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_connections
    ADD CONSTRAINT remnawave_connections_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY remnawave_database_setups
    ADD CONSTRAINT remnawave_database_setups_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_hosts_snapshot
    ADD CONSTRAINT remnawave_hosts_snapshot_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_metrics
    ADD CONSTRAINT remnawave_metrics_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY remnawave_metrics
    ADD CONSTRAINT remnawave_metrics_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_nodes_snapshot
    ADD CONSTRAINT remnawave_nodes_snapshot_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_runtimes
    ADD CONSTRAINT remnawave_runtimes_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_services
    ADD CONSTRAINT remnawave_services_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;

ALTER TABLE ONLY remnawave_services
    ADD CONSTRAINT remnawave_services_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_user_sync
    ADD CONSTRAINT remnawave_user_sync_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY remnawave_users_snapshot
    ADD CONSTRAINT remnawave_users_snapshot_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES remnawave_connections(id) ON DELETE CASCADE;

ALTER TABLE ONLY search_hits
    ADD CONSTRAINT search_hits_admin_id_fkey FOREIGN KEY (admin_id) REFERENCES admins(id) ON DELETE CASCADE;

ALTER TABLE ONLY security_apply_state
    ADD CONSTRAINT security_apply_state_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY security_detector_status
    ADD CONSTRAINT security_detector_status_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY security_profiles
    ADD CONSTRAINT security_profiles_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY subscription_page_instances
    ADD CONSTRAINT subscription_page_instances_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY subscription_page_instances
    ADD CONSTRAINT subscription_page_instances_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT;

ALTER TABLE ONLY subscription_page_instances
    ADD CONSTRAINT subscription_page_instances_remnawave_connection_id_fkey FOREIGN KEY (remnawave_connection_id) REFERENCES remnawave_connections(id) ON DELETE SET NULL;

ALTER TABLE ONLY synthetic_probes
    ADD CONSTRAINT synthetic_probes_connection_unit_id_fkey FOREIGN KEY (connection_unit_id) REFERENCES connection_bundles(id) ON DELETE CASCADE;

ALTER TABLE ONLY synthetic_probes
    ADD CONSTRAINT synthetic_probes_node_id_fkey FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

-- Invariants

CREATE FUNCTION flow_project_node_ids(blocks jsonb) RETURNS TABLE(node_id text)
    LANGUAGE sql STABLE
    AS $$
    WITH block_data AS (
        SELECT block->'data' AS data
        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(blocks)='array' THEN blocks ELSE '[]'::jsonb END) block
    )
    SELECT value FROM block_data,
        LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(data->'assigned_node_ids')='array'
            THEN data->'assigned_node_ids' ELSE '[]'::jsonb END) value
    UNION
    SELECT data->>'node_id' FROM block_data WHERE NULLIF(data->>'node_id', '') IS NOT NULL
    UNION
    SELECT m.node_id FROM block_data d
    LEFT JOIN flow_balancers b ON b.id=d.data->>'balancer_id'
    JOIN node_group_members m ON m.group_id=CASE WHEN NULLIF(d.data->>'balancer_id', '') IS NOT NULL
        THEN b.node_group_id ELSE d.data->>'node_group_id' END
    WHERE d.data->>'assignment_mode'='node_group';
$$;

CREATE FUNCTION flow_project_inventory(flow_id text) RETURNS TABLE(node_id text)
    LANGUAGE sql STABLE
    AS $$
    SELECT node_id FROM connection_bundle_nodes WHERE bundle_id=flow_id
    UNION
    SELECT refs.node_id FROM connection_bundles b
    JOIN flow_graphs g ON g.bundle_id=b.id
    JOIN flow_blocks block ON block.graph_id=g.id
    CROSS JOIN LATERAL flow_project_node_ids(jsonb_build_array(jsonb_build_object('data', block.data_json))) refs
    WHERE b.id=flow_id AND (g.version_id IS NULL OR g.version_id IN (b.active_version_id, b.draft_version_id))
    UNION
    SELECT refs.node_id FROM connection_bundles b
    JOIN connection_bundle_versions v ON v.id IN (b.active_version_id, b.draft_version_id)
    CROSS JOIN LATERAL flow_project_node_ids(v.graph_snapshot_json->'blocks') refs
    WHERE b.id=flow_id;
$$;

CREATE FUNCTION check_flow_project_nodes(owner_id text, node_ids text[]) RETURNS void
    LANGUAGE plpgsql STABLE
    AS $$
DECLARE invalid_node TEXT;
BEGIN
    IF owner_id IS NULL THEN RETURN; END IF;
    SELECT COALESCE(ref, '<missing>') INTO invalid_node FROM unnest(node_ids) ref
    LEFT JOIN nodes n ON n.id=ref WHERE n.project_id IS DISTINCT FROM owner_id LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'Flow project mismatch: node % is missing, unassigned or belongs to another project', invalid_node USING ERRCODE='23514';
    END IF;
END;
$$;

CREATE FUNCTION check_flow_project_inventory(flow_id text, owner_id text) RETURNS void
    LANGUAGE plpgsql STABLE
    AS $$
BEGIN
    PERFORM check_flow_project_nodes(owner_id, ARRAY(SELECT node_id FROM flow_project_inventory(flow_id)));
    IF EXISTS (
        SELECT 1 FROM flow_generated_resources r
        LEFT JOIN remnawave_connections c ON c.id=r.metadata_json->>'connection_id'
        WHERE r.bundle_id=flow_id AND NULLIF(r.metadata_json->>'connection_id', '') IS NOT NULL
        AND c.project_id IS DISTINCT FROM owner_id
    ) THEN
        RAISE EXCEPTION 'Flow project mismatch: generated resource belongs to another or missing Remnawave connection' USING ERRCODE='23514';
    END IF;
END;
$$;

CREATE FUNCTION check_workspace_pool_owner() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE owner TEXT; node_owner TEXT;
BEGIN
 IF TG_TABLE_NAME='node_group_members' THEN
   SELECT project_id INTO owner FROM node_groups WHERE id=NEW.group_id;
   SELECT project_id INTO node_owner FROM nodes WHERE id=NEW.node_id;
   IF owner IS NOT NULL AND node_owner IS DISTINCT FROM owner THEN
     RAISE EXCEPTION 'node is outside the pool workspace' USING ERRCODE='23514';
   END IF;
 ELSE
   IF TG_OP='UPDATE' AND OLD.project_id IS NOT NULL AND NEW.project_id IS DISTINCT FROM OLD.project_id THEN
     RAISE EXCEPTION 'workspace ownership is immutable' USING ERRCODE='23514';
   END IF;
   IF TG_TABLE_NAME='flow_balancers' THEN
     SELECT project_id INTO owner FROM node_groups WHERE id=NEW.node_group_id;
     IF NEW.project_id IS NULL THEN NEW.project_id := owner; END IF;
     IF NEW.project_id IS NOT NULL AND owner IS DISTINCT FROM NEW.project_id THEN
       RAISE EXCEPTION 'pool is outside the balancer workspace' USING ERRCODE='23514';
     END IF;
   END IF;
 END IF;
 RETURN NEW;
END $$;

CREATE FUNCTION ensure_flow_child_project() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE owner_id TEXT; refs TEXT[]; connection_owner TEXT;
BEGIN
    SELECT project_id INTO owner_id FROM connection_bundles WHERE id=NEW.bundle_id FOR SHARE;
    IF owner_id IS NULL THEN RETURN NEW; END IF;
    IF TG_TABLE_NAME='connection_bundle_nodes' THEN
        refs := ARRAY[NEW.node_id];
    ELSIF TG_TABLE_NAME='flow_blocks' THEN
        refs := ARRAY(SELECT node_id FROM flow_project_node_ids(jsonb_build_array(jsonb_build_object('data', NEW.data_json))));
    ELSIF TG_TABLE_NAME='connection_bundle_versions' THEN
        refs := ARRAY(SELECT node_id FROM flow_project_node_ids(NEW.graph_snapshot_json->'blocks'));
    ELSE
        IF NULLIF(NEW.metadata_json->>'connection_id', '') IS NOT NULL THEN
            SELECT project_id INTO connection_owner FROM remnawave_connections WHERE id=NEW.metadata_json->>'connection_id';
            IF connection_owner IS DISTINCT FROM owner_id THEN
                RAISE EXCEPTION 'Flow resource and Remnawave connection belong to different projects' USING ERRCODE='23514';
            END IF;
        END IF;
        RETURN NEW;
    END IF;
    PERFORM check_flow_project_nodes(owner_id, refs);
    RETURN NEW;
END;
$$;

CREATE FUNCTION ensure_flow_project() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP='UPDATE' AND OLD.project_id IS NOT NULL AND NEW.project_id IS DISTINCT FROM OLD.project_id THEN
        RAISE EXCEPTION 'Flow project cannot be changed once assigned' USING ERRCODE='23514';
    END IF;
    IF NEW.project_id IS NOT NULL THEN
        PERFORM check_flow_project_inventory(NEW.id, NEW.project_id);
        PERFORM check_flow_project_nodes(NEW.project_id, ARRAY(
            SELECT refs.node_id FROM connection_bundle_versions v
            CROSS JOIN LATERAL flow_project_node_ids(v.graph_snapshot_json->'blocks') refs
            WHERE v.id IN (NEW.active_version_id, NEW.draft_version_id)
        ));
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION ensure_node_project() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    connection_project TEXT;
BEGIN
    IF NEW.connection_id IS NOT NULL THEN
        SELECT project_id INTO connection_project FROM remnawave_connections WHERE id = NEW.connection_id;
        IF connection_project IS NOT NULL THEN
            IF NEW.project_id IS NULL THEN
                NEW.project_id := connection_project;
            ELSIF NEW.project_id <> connection_project THEN
                RAISE EXCEPTION 'node and Remnawave connection belong to different projects' USING ERRCODE = '23514';
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION ensure_remnawave_project() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.project_id IS NULL THEN
        NEW.project_id := 'project_' || NEW.id;
        INSERT INTO projects (id, name, created_at, updated_at)
        VALUES (NEW.project_id, left(COALESCE(NULLIF(btrim(NEW.name), ''), 'Remnawave'), 120), NEW.created_at, NEW.created_at)
        ON CONFLICT (id) DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION preserve_infrastructure_project() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.project_id IS NOT NULL AND NEW.project_id IS DISTINCT FROM OLD.project_id THEN
        RAISE EXCEPTION 'Infrastructure project cannot be changed once assigned' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION protect_existing_selfsteal() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('existing-selfsteal:' || NEW.node_id, 0));
    IF TG_TABLE_NAME = 'node_existing_selfsteal' THEN
        IF EXISTS (SELECT 1 FROM agent_tasks WHERE node_id = NEW.node_id
            AND (kind LIKE 'decoy.install%' OR kind = 'decoy.remove')
            AND status IN ('pending', 'leased', 'running')) THEN
            RAISE EXCEPTION 'Дождитесь завершения установки или удаления сайта перед подключением существующего SelfSteal';
        END IF;
    ELSE
        IF EXISTS (SELECT 1 FROM node_existing_selfsteal WHERE node_id = NEW.node_id) THEN
            RAISE EXCEPTION 'На ноде подключён существующий SelfSteal. Используйте его настройки; установка шаблона и удаление сайта заблокированы';
        END IF;
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION switch_primary_domain_certificate() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF NEW.domain IS DISTINCT FROM OLD.domain
    AND NEW.cert_not_after IS NOT DISTINCT FROM OLD.cert_not_after
    AND NEW.cert_checked_at IS NOT DISTINCT FROM OLD.cert_checked_at
    AND NEW.cert_issuer IS NOT DISTINCT FROM OLD.cert_issuer THEN
  SELECT d.cert_issuer,d.cert_not_after,d.cert_checked_at,d.cert_last_error
    INTO NEW.cert_issuer,NEW.cert_not_after,NEW.cert_checked_at,NEW.cert_last_error
    FROM node_domains d WHERE d.node_id=NEW.id AND d.domain=lower(NEW.domain);
  NEW.cert_issuer:=COALESCE(NEW.cert_issuer,'');
  NEW.cert_last_error:=COALESCE(NEW.cert_last_error,'');
  NEW.cert_days_left:=NULL;
  NEW.cert_dns_names:=ARRAY[]::text[];
  NEW.cert_serial_hex:='';
 END IF;
 RETURN NEW;
END $$;

CREATE FUNCTION sync_flow_block_domain_ref() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 NEW.node_domain_id := NULLIF(NEW.data_json->>'node_domain_id','');
 RETURN NEW;
END $$;

CREATE FUNCTION sync_primary_node_domain() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF COALESCE(NEW.domain,'')<>'' THEN
  INSERT INTO node_domains(id,node_id,domain,managed,dns_mode,cert_mode,cert_issuer,cert_not_after,cert_checked_at,cert_last_error)
  VALUES ('nd_'||substr(md5(NEW.id||':'||lower(NEW.domain)),1,24),NEW.id,lower(NEW.domain),
   COALESCE(NEW.domain_source,'') NOT IN ('remnawave_address','certificate'),
   CASE WHEN NEW.dns_mode='cloudflare_auto' THEN NEW.dns_mode ELSE 'manual' END,
   CASE WHEN NEW.cert_mode IN ('none','auto_issue','install_later','existing') THEN NEW.cert_mode ELSE 'install_later' END,
   COALESCE(NEW.cert_issuer,''),NEW.cert_not_after,NEW.cert_checked_at,COALESCE(NEW.cert_last_error,''))
  ON CONFLICT(node_id,domain) DO UPDATE SET
   managed=node_domains.managed OR EXCLUDED.managed,dns_mode=EXCLUDED.dns_mode,cert_mode=EXCLUDED.cert_mode,
   cert_issuer=EXCLUDED.cert_issuer,cert_not_after=EXCLUDED.cert_not_after,
   cert_checked_at=EXCLUDED.cert_checked_at,cert_last_error=EXCLUDED.cert_last_error,updated_at=NOW();
 END IF;
 RETURN NEW;
END $$;

CREATE TRIGGER existing_selfsteal_adopt_guard BEFORE INSERT OR UPDATE OF service, path, revision ON node_existing_selfsteal FOR EACH ROW EXECUTE FUNCTION protect_existing_selfsteal();

CREATE TRIGGER existing_selfsteal_task_guard BEFORE INSERT ON agent_tasks FOR EACH ROW WHEN (((new.kind ~~ 'decoy.install%'::text) OR (new.kind = 'decoy.remove'::text))) EXECUTE FUNCTION protect_existing_selfsteal();

CREATE TRIGGER flow_block_domain_ref BEFORE INSERT OR UPDATE OF data_json ON flow_blocks FOR EACH ROW EXECUTE FUNCTION sync_flow_block_domain_ref();

CREATE TRIGGER flow_block_project BEFORE INSERT OR UPDATE ON flow_blocks FOR EACH ROW EXECUTE FUNCTION ensure_flow_child_project();

CREATE TRIGGER flow_member_project BEFORE INSERT OR UPDATE ON connection_bundle_nodes FOR EACH ROW EXECUTE FUNCTION ensure_flow_child_project();

CREATE TRIGGER flow_project_on_write BEFORE INSERT OR UPDATE OF project_id, active_version_id, draft_version_id ON connection_bundles FOR EACH ROW EXECUTE FUNCTION ensure_flow_project();

CREATE TRIGGER flow_resource_project BEFORE INSERT OR UPDATE ON flow_generated_resources FOR EACH ROW EXECUTE FUNCTION ensure_flow_child_project();

CREATE TRIGGER flow_version_project BEFORE INSERT OR UPDATE ON connection_bundle_versions FOR EACH ROW EXECUTE FUNCTION ensure_flow_child_project();

CREATE TRIGGER node_project_on_write BEFORE INSERT OR UPDATE OF connection_id, project_id ON nodes FOR EACH ROW EXECUTE FUNCTION ensure_node_project();

CREATE TRIGGER preserve_connection_project BEFORE UPDATE OF project_id ON remnawave_connections FOR EACH ROW EXECUTE FUNCTION preserve_infrastructure_project();

CREATE TRIGGER preserve_node_project BEFORE UPDATE OF project_id ON nodes FOR EACH ROW EXECUTE FUNCTION preserve_infrastructure_project();

CREATE TRIGGER primary_domain_certificate_switch BEFORE UPDATE OF domain ON nodes FOR EACH ROW EXECUTE FUNCTION switch_primary_domain_certificate();

CREATE TRIGGER primary_node_domain_sync AFTER INSERT OR UPDATE OF domain, dns_mode, cert_mode, cert_issuer, cert_not_after, cert_checked_at, cert_last_error ON nodes FOR EACH ROW EXECUTE FUNCTION sync_primary_node_domain();

CREATE TRIGGER remnawave_project_on_insert BEFORE INSERT ON remnawave_connections FOR EACH ROW EXECUTE FUNCTION ensure_remnawave_project();

CREATE TRIGGER workspace_balancer_owner BEFORE INSERT OR UPDATE ON flow_balancers FOR EACH ROW EXECUTE FUNCTION check_workspace_pool_owner();

CREATE TRIGGER workspace_pool_members BEFORE INSERT OR UPDATE ON node_group_members FOR EACH ROW EXECUTE FUNCTION check_workspace_pool_owner();

CREATE TRIGGER workspace_pool_owner BEFORE UPDATE ON node_groups FOR EACH ROW EXECUTE FUNCTION check_workspace_pool_owner();

-- Scheduled agent updates also work before the first rollout is created.
CREATE TABLE core_agent_rollouts (
    id text PRIMARY KEY, project_id text NOT NULL, active boolean NOT NULL,
    created_at timestamptz NOT NULL, body jsonb NOT NULL
);
CREATE UNIQUE INDEX core_agent_rollout_active ON core_agent_rollouts(project_id) WHERE active;

-- Compatibility inventory of panel backups. No storage credentials or schedules are seeded.
CREATE TABLE backup_profiles (
    id text PRIMARY KEY,
    name text NOT NULL,
    target_type text DEFAULT 'local'::text NOT NULL,
    schedule text DEFAULT 'none'::text NOT NULL,
    s3_endpoint text,
    s3_bucket text,
    s3_region text DEFAULT 'auto'::text NOT NULL,
    s3_path_prefix text DEFAULT 'axottle-backups/'::text NOT NULL,
    encrypted boolean DEFAULT true NOT NULL,
    retention_count integer DEFAULT 7 NOT NULL,
    metadata_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE backup_runs (
    id text PRIMARY KEY,
    profile_id text NOT NULL REFERENCES backup_profiles(id) ON DELETE CASCADE,
    status text DEFAULT 'pending'::text NOT NULL,
    target_type text NOT NULL,
    archive_path text,
    s3_key text,
    size_bytes bigint,
    sha256 text,
    pg_dump_version text,
    duration_ms integer,
    error_message text,
    components_json jsonb DEFAULT '[]'::jsonb NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    storage_snapshot_json jsonb DEFAULT '{}'::jsonb NOT NULL
);
CREATE INDEX idx_backup_runs_created ON backup_runs (created_at DESC);
CREATE INDEX idx_backup_runs_profile ON backup_runs (profile_id);
