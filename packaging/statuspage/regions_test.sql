-- Run in an empty disposable database with psql, from this directory.
\set ON_ERROR_STOP on
CREATE ROLE axottle_status;
CREATE SCHEMA axottle_watch;
CREATE TABLE axottle_watch.managed (id text, agent_id text, online boolean, last_heartbeat_at timestamptz, paused boolean, collect boolean);
CREATE TABLE axottle_watch.snapshot (node_id text, checked_at timestamptz, services text, warp text, health text, incidents jsonb);
CREATE TABLE nodes (id text, country_code text, project_id text, ip text, domain text);
CREATE TABLE agent_tasks (node_id text, agent_id text, kind text, created_by text, status text, created_at timestamptz, finished_at timestamptz, result_json jsonb);
CREATE TABLE system_settings (key text, updated_at timestamptz, value_json jsonb);
\ir install.sql
\ir install.sql
BEGIN;
INSERT INTO nodes VALUES ('n','de','p','192.0.2.1','Example.org.');
INSERT INTO axottle_watch.managed VALUES ('n','a',true,now(),false,true);
INSERT INTO axottle_watch.snapshot VALUES ('n',now(),'healthy','healthy','degraded','[{"key":"availability"}]');
INSERT INTO agent_tasks VALUES ('n','a','listener.inspect','axottle-watch','succeeded',now(),now(),'{"targets":[{"supported":true,"free":false}]}');
CREATE FUNCTION pg_temp.expect(want text) RETURNS void LANGUAGE plpgsql AS $$
DECLARE actual text;
BEGIN
 SELECT state INTO STRICT actual FROM axottle_status.regions WHERE country='DE';
 IF actual IS DISTINCT FROM want THEN RAISE EXCEPTION 'expected %, got %', want,actual; END IF;
END $$;
SELECT pg_temp.expect('unknown');
INSERT INTO system_settings VALUES ('availability.v1.n',now(),'{
 "project":"p","agent":"a","ip":"192.0.2.1","host":"example.org","sources":{
 "core":{"code":"ok","ok":1,"total":1},"xray":{"code":"ok","ok":3,"total":3},
 "remote":{"alarm":true,"code":"tls_timeout","ok":0,"total":1}}}');
SET LOCAL ROLE axottle_status;
SELECT pg_temp.expect('up');
RESET ROLE;
-- An unconfirmed recovery in Watch must not erase positive direct evidence.
UPDATE axottle_watch.snapshot SET health='unknown';
SELECT pg_temp.expect('up');
UPDATE axottle_watch.snapshot SET checked_at=now()-interval '4 minutes';
SELECT pg_temp.expect('unknown');
UPDATE axottle_watch.snapshot SET checked_at=now(),incidents='[{"key":"availability"},{"key":"other"}]';
SELECT pg_temp.expect('unknown');
UPDATE axottle_watch.snapshot SET incidents='[{"key":"availability"}]';
UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,xray,stale}','true');
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET value_json=jsonb_set(value_json #- '{sources,xray,stale}','{sources,xray,ok}','2');
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,xray,ok}','3') #- '{sources,core}';
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,core}','{"alarm":true,"code":"ok","ok":1,"total":1}');
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET value_json=value_json #- '{sources,core,alarm}';
SELECT pg_temp.expect('up');
UPDATE axottle_watch.snapshot SET health='degraded';
UPDATE system_settings SET value_json=jsonb_set(value_json,'{agent}','"old"');
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET value_json=jsonb_set(value_json,'{agent}','"a"'),updated_at=now()-interval '4 minutes';
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET updated_at=now(),value_json=jsonb_set(value_json,'{sources,xray}','{"alarm":true,"ok":2,"total":3}');
SELECT pg_temp.expect('partial');
UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,xray,stale}','true');
SELECT pg_temp.expect('unknown');
UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,core}','{"alarm":true,"ok":0,"total":1}');
SELECT pg_temp.expect('partial');
UPDATE system_settings SET value_json=jsonb_set(value_json,'{sources,xray}','{"alarm":true,"ok":0,"total":3}');
SELECT pg_temp.expect('down');
UPDATE axottle_watch.managed SET paused=true;
SELECT pg_temp.expect('unknown');
UPDATE axottle_watch.managed SET paused=false;
UPDATE axottle_watch.snapshot SET incidents='[{"key":"queue"}]';
SELECT pg_temp.expect('up');
UPDATE axottle_watch.snapshot SET incidents='[{"key":"other"},{"key":"availability"}]';
SELECT pg_temp.expect('unknown');
UPDATE axottle_watch.snapshot SET incidents='[{"key":"listeners"}]';
SELECT pg_temp.expect('down');
UPDATE axottle_watch.snapshot SET incidents='[]',health='healthy';
SELECT pg_temp.expect('up');
UPDATE axottle_watch.snapshot SET warp='degraded';
SELECT pg_temp.expect('down');
UPDATE axottle_watch.snapshot SET warp='unassigned';
UPDATE agent_tasks SET created_at=now()-interval '13 minutes';
SELECT pg_temp.expect('unknown');
ROLLBACK;
