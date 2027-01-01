DO $$
BEGIN
  INSERT INTO biz_suppliers(id,scope_key,f_name,f_rating,device_id,start_at,end_at,status)
    VALUES ('A','east','code',3,'device','2026-01-01','2026-01-03','ACTIVE');
  BEGIN
    INSERT INTO biz_suppliers(id,scope_key,f_name,f_rating) VALUES ('B','east','code',3);
    RAISE EXCEPTION 'duplicate accepted';
  EXCEPTION WHEN unique_violation THEN NULL;
  END;
  UPDATE biz_suppliers SET deleted_at=now() WHERE id='A';
  INSERT INTO biz_suppliers(id,scope_key,f_name,f_rating) VALUES ('B','east','code',3);
  BEGIN
    UPDATE biz_suppliers SET device_id='device', start_at='2026-01-02', end_at='2026-01-04',status='ACTIVE' WHERE id='B';
    RAISE EXCEPTION 'overlap accepted';
  EXCEPTION WHEN exclusion_violation THEN NULL;
  END;
  BEGIN
    UPDATE biz_suppliers SET approver_id='user', submitter_id='user' WHERE id='B';
    RAISE EXCEPTION 'self approval accepted';
  EXCEPTION WHEN check_violation THEN NULL;
  END;
  BEGIN
    UPDATE biz_suppliers SET verifier_id='user', executor_id='user' WHERE id='B';
    RAISE EXCEPTION 'self verification accepted';
  EXCEPTION WHEN check_violation THEN NULL;
  END;
END $$;
