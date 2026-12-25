-- 讨论稿，仅在演示临时库中运行。依赖 sessions、events、learning_targets 三张现有表。
-- 每个会话内按 seq 排序，跨会话分页用本表自己的全局行号。
CREATE TABLE study_turn (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL REFERENCES sessions(id),
  target_id TEXT NOT NULL REFERENCES learning_targets(id),
  target_version INTEGER NOT NULL,
  student_event TEXT NOT NULL UNIQUE REFERENCES events(id),
  teacher_event TEXT UNIQUE REFERENCES events(id),
  state TEXT NOT NULL CHECK(state IN ('pending','done','failed','stopped')),
  CHECK((state='done')=(teacher_event IS NOT NULL))
);
CREATE INDEX study_by_target ON study_turn(target_id,target_version,seq DESC);
CREATE INDEX study_by_session ON study_turn(session_id,seq DESC);

-- 只允许同一会话、同一课程的两条原话组成一轮。未完成的老师输出只作临时展示。
CREATE TRIGGER study_start BEFORE INSERT ON study_turn BEGIN
 SELECT CASE WHEN NEW.state!='pending' OR NOT EXISTS (
  SELECT 1 FROM events e JOIN sessions s ON s.id=e.session_id
  JOIN learning_targets t ON t.id=NEW.target_id AND t.source_id=s.source_id
  WHERE e.id=NEW.student_event AND e.event_type='study_student'
    AND e.session_id=NEW.session_id AND t.semantic_version=NEW.target_version
    AND json_extract(e.payload_json,'$.turn_id')=NEW.id
 ) THEN RAISE(ABORT,'wrong student, session or target version') END;
END;
CREATE TRIGGER study_finish BEFORE UPDATE ON study_turn BEGIN
 SELECT CASE WHEN OLD.state='done' OR OLD.id!=NEW.id OR OLD.seq!=NEW.seq OR OLD.student_event!=NEW.student_event
   OR OLD.session_id!=NEW.session_id OR OLD.target_id!=NEW.target_id OR OLD.target_version!=NEW.target_version
   OR (NEW.state='done' AND NOT EXISTS (
    SELECT 1 FROM events e WHERE e.id=NEW.teacher_event AND e.session_id=NEW.session_id
    AND e.event_type='study_teacher' AND json_extract(e.payload_json,'$.turn_id')=NEW.id
   )) THEN RAISE(ABORT,'wrong teacher, changed identity or duplicate finish') END;
END;

-- 每一行是一条有原文依据的观察。生成新记录时追加，撤回或替换只更改原行的状态。
CREATE TABLE study_observation (
  id TEXT PRIMARY KEY,
  turn_id TEXT NOT NULL REFERENCES study_turn(id),
  event_id TEXT NOT NULL REFERENCES events(id),
  kind TEXT NOT NULL CHECK(kind IN ('method','question','correction','demo','explanation')),
  quote TEXT NOT NULL CHECK(length(trim(quote))>0),
  summary TEXT NOT NULL CHECK(length(trim(summary))>0),
  replaces TEXT REFERENCES study_observation(id),
  state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','superseded','withdrawn')),
  UNIQUE(event_id,kind,quote)
);
CREATE TRIGGER study_attribution BEFORE INSERT ON study_observation BEGIN
 SELECT CASE WHEN NOT EXISTS (
   SELECT 1 FROM study_turn t JOIN events e ON e.id=NEW.event_id
   WHERE t.id=NEW.turn_id AND t.state='done'
    AND e.id=CASE WHEN NEW.kind='demo' THEN t.teacher_event ELSE t.student_event END
    AND instr(json_extract(e.payload_json,'$.text'), NEW.quote)>0
 ) THEN RAISE(ABORT,'speaker or quote mismatch') END;
 SELECT CASE WHEN NEW.replaces IS NOT NULL AND NOT EXISTS (
   SELECT 1 FROM study_observation o JOIN study_turn a ON a.id=o.turn_id JOIN study_turn b ON b.id=NEW.turn_id
   WHERE o.id=NEW.replaces AND o.state='active' AND o.kind=NEW.kind
     AND a.target_id=b.target_id AND a.target_version=b.target_version AND a.seq<b.seq
 ) THEN RAISE(ABORT,'invalid replacement') END;
END;
CREATE TRIGGER study_keep_source BEFORE UPDATE OF id,turn_id,event_id,kind,quote,summary,replaces ON study_observation BEGIN
 SELECT RAISE(ABORT,'append a revision instead');
END;

-- revision 同时保护人工笔记和自动整理。生成器只更新游标，禁止全行覆盖。
CREATE TABLE study_notebook (
  target_id TEXT NOT NULL REFERENCES learning_targets(id),
  target_version INTEGER NOT NULL,
  revision INTEGER NOT NULL DEFAULT 0,
  through_seq INTEGER NOT NULL DEFAULT 0,
  handwritten TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(target_id,target_version)
);
CREATE TABLE study_job (
  target_id TEXT NOT NULL, target_version INTEGER NOT NULL,
  wanted_seq INTEGER NOT NULL, lease_until INTEGER, tries INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(target_id,target_version),
  FOREIGN KEY(target_id,target_version) REFERENCES study_notebook(target_id,target_version)
);
-- 每项复习建议引用一条观察。撤下建议不删除问题，解决一个问题不关闭整个目标。
CREATE TABLE study_review (
  observation_id TEXT PRIMARY KEY REFERENCES study_observation(id),
  state TEXT NOT NULL CHECK(state IN ('open','later','hidden','answered')),
  next_at INTEGER, reason TEXT NOT NULL,
  result_event TEXT REFERENCES events(id)
);
