-- Seed for the local simulators: cmd/sbsim (S&B) and cmd/vendorsim (TNG, Setel).
-- Idempotent: fixed ids, re-running updates in place. Everything is on
-- facility 9999 so it never matches a real site or snb_config.
--
--   docker exec -i db psql -U postgres -v sim_host=host.docker.internal < cmd/sim-seed.sql
--
-- sim_host is where the backend reaches the simulators: host.docker.internal
-- when the backend runs in docker on the Mac, localhost (default) when it
-- runs with go run.
--
-- The sshKey below is a throwaway key generated for this file. vendorsim does
-- not verify signatures; the TNG client only needs a valid RSA key to sign.

\if :{?sim_host}
\else
\set sim_host localhost
\endif

begin;

insert into integrator_config (id, name, display_name, integrator_name, sp_id, url, extra,
                               tax_rate, surcharge, surchange_type)
values ('5a000000-0000-0000-0000-000000000001', 'sim-tng', 'TNG (simulator)', 'tng', '99',
        'http://' || :'sim_host' || ':9091',
        json_build_object('sshKey', '-----BEGIN PRIVATE KEY-----
MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKYwggSiAgEAAoIBAQCRHz/l4BTOjHDo
rpMqGxFOUkNiP9f4MTTSMgBAkz7sIMqsn3pzS68gj/9/6h11afiWpvf51s9gq5Ws
zPjmPtRTGlNA21NzVkksA+pNov5ZaumiWi2yIRKpiAVdgnWTcVBQimwET3NcBs7v
cwQKikVrKD9VE8ceAcHKA9aiNgePTkiD7SnKuc0Nf+nPOCGKFHqoX3svtAKKKm6a
TwWH2kz5m1tVZYkwhoYTr1mKxLJpiI2u96RG7dN6TIiTH33tVbl/yzuNefdKMoRt
PRI3v9DmEqYi5rRzhIuWqNWpMs2OhXLstUhDn19oA7K/oUdjaZJUPBuMyTAEYe8o
BndO9zI5AgMBAAECggEAGmfV+9kZ2BpoSgJH30u1Cqv/vE8TGEM10gBMmPNh6duu
nRnYkUWGbFWfPxJlgVGCrMDdUp2yNqwJ7DsQl+57OlLKLr0psk0TO9nLhoxfnPwN
3l9rvKN1bpkEJudfxvABleIV9PPS8P4BJcMnC1bs+ipE2dFjM/PMY9puca4Ekp+8
/4zTpKF5PjkM65us5ltbJBtthHAsnqOFs9q6YUr1chLPovGj+WPU9vnc8VXXY2is
CzRgC0VJlOWATTrLX29fbNfnC8YgPODrt7j1yANvfSAHEZiYpSz9DemJOiGsvMqq
uOxWeYjR7daR/uMF8Kx9L7kOuL+UkgbSMYFwoVNqLQKBgQDB/ktVMeLJNiyx4Y1G
YdPDkPiZ1inGPzu9NjsCx9nI1psTDBo7SgwXgzk1ezDw6pSPBc16+TKJ53ZjxLCG
URKHEPFbIeaBfgb27C6tm1s2+AgkyROuGPi4NXGG3f1gMemOT3Zu8tLY0H7do5/p
H/nfTLuPA/rhRENAQvuiDCAOJQKBgQC/ggNgb1GAzUbySy4FDn8Z40KWBYbBp9kY
HiR1/VLFWE5O+pTRVPN+KNbgkROWXIXHgGS3GKqaxwzXAcWi87OZ0WtmSQUH3utC
cDdWcq/TMF8NevThRc+Ge9F6F08xCZrr2jU049I+DFpVuC8vPo8rQuuSwkeknVgW
0cWfcMqlhQKBgC/AbMK32N82mqHep2vfwMSu9sLHWNkXz5ivtK7mitFJIjr6C6r0
ey1+e6KShGWJGLBr+TyAAtS3SQkd7WXipvDgVsjb+2V8pDI7yPGrADTzsO19IX8F
XpPZc+yC0E/ReXAyVzDQTN5Z1CCymjZETLmOpcx6alLw/qze0Bn/ahSRAoGAMRtA
jGjfCF0a9SRL/6Xw941r1JZEMMI+i82m4c58e/gh1GSy5l6XNWF5gAoTcLn23+pP
aRfdH2UtKLDeoeNFyYqGtKrCrHr/7oBh4Dv2U/wSU52Uz3McPMrhMyJo/xUMca/5
dr94eMqoG1ToXH/5LEmzqGVDA7YJEYjm2PSOMhUCgYAD2WOoA45Q2XBtJjwZA5M8
Xc1MlI+FSUiiUF4X3TmXuUIR/B1MGq85xjHMdlQ3L1HzxJnQFj4Lcxtdt98ENNmj
TckpWmTuFTFStjmmHhY7mzkhpkQPR9P1IqLE7sGiHfASZGgSR9JLNqiRYHh5NJek
eVi5Toj+aYWAV7b9tHAIVg==
-----END PRIVATE KEY-----'),
        8, 0, 'exact'),
       ('5a000000-0000-0000-0000-000000000002', 'sim-setel', 'Setel (simulator)', 'setel', null,
        'http://' || :'sim_host' || ':9092',
        '{}',
        0, 0, 'exact')
on conflict (id) do update set name            = excluded.name,
                               display_name    = excluded.display_name,
                               integrator_name = excluded.integrator_name,
                               sp_id           = excluded.sp_id,
                               url             = excluded.url,
                               extra           = excluded.extra,
                               tax_rate        = excluded.tax_rate,
                               surcharge       = excluded.surcharge,
                               surchange_type  = excluded.surchange_type,
                               deleted_at      = null;

-- Setel keys are per site. vendorsim does not check them.
insert into integrator_site (id, integrator_config_id, provider_id, client_id, vendor_location_id, api_key, api_secret)
values ('5a000000-0000-0000-0000-000000000011', '5a000000-0000-0000-0000-000000000001', 9901, 'SIM-TNG-CLIENT', '9999', null, null),
       ('5a000000-0000-0000-0000-000000000012', '5a000000-0000-0000-0000-000000000002', 9902, null, 'SIM-LOC-9999', 'sim', 'sim')
on conflict (id) do update set provider_id        = excluded.provider_id,
                               client_id          = excluded.client_id,
                               vendor_location_id = excluded.vendor_location_id,
                               api_key            = excluded.api_key,
                               api_secret         = excluded.api_secret;

insert into integrator_site_facility (site_id, integrator_config_id, facility)
values ('5a000000-0000-0000-0000-000000000011', '5a000000-0000-0000-0000-000000000001', '9999'),
       ('5a000000-0000-0000-0000-000000000012', '5a000000-0000-0000-0000-000000000002', '9999')
on conflict do nothing;

-- Final messages for facility 9999 go to sbsim. Its basic auth is not checked.
insert into snb_config (id, name, username, password, endpoint, facility, device)
values ('5a000000-0000-0000-0000-000000000021', 'S&B (simulator)', 'sim', 'sim',
        'http://' || :'sim_host' || ':9090', '{9999}', '{101,102,201,202}')
on conflict (id) do update set endpoint = excluded.endpoint,
                               facility = excluded.facility,
                               device   = excluded.device;

commit;
