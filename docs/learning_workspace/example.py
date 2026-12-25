"""Offline SQL design check on four empty v3 tables, using only synthetic observations. Run with Python 3.10+ and SQLite JSON1."""
import json,sqlite3,tempfile
from pathlib import Path
BASE="""
CREATE TABLE IF NOT EXISTS sources (
   id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', source_type TEXT NOT NULL DEFAULT '',
   origin_path TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '',
   revision INTEGER NOT NULL DEFAULT 1, metadata_json TEXT NOT NULL DEFAULT '{}',
   created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sessions (
   id TEXT PRIMARY KEY, mode TEXT NOT NULL DEFAULT 'study', subject TEXT NOT NULL DEFAULT '',
   source_id TEXT NOT NULL DEFAULT '', target_kp_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
   status TEXT NOT NULL DEFAULT 'active', weakness_doc_path TEXT NOT NULL DEFAULT '',
   created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS events (
   id TEXT PRIMARY KEY, session_id TEXT NOT NULL DEFAULT '', kp_id TEXT NOT NULL DEFAULT '',
   event_type TEXT NOT NULL DEFAULT '', payload_json TEXT NOT NULL DEFAULT '{}',
   created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS learning_targets (
   id TEXT PRIMARY KEY,
   kp_id TEXT NOT NULL DEFAULT '',
   source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
   chunk_id TEXT NOT NULL DEFAULT '',
   subject TEXT NOT NULL DEFAULT '',
   chapter TEXT NOT NULL DEFAULT '',
   title TEXT NOT NULL DEFAULT '',
   action_goal TEXT NOT NULL DEFAULT '',
   conditions_json TEXT NOT NULL DEFAULT '[]',
   pitfalls TEXT NOT NULL DEFAULT '',
   short_example TEXT NOT NULL DEFAULT '',
   source_locator TEXT NOT NULL DEFAULT '',
   origin_tag TEXT NOT NULL DEFAULT 'extracted',
   expansion_state TEXT NOT NULL DEFAULT 'expanded',
   gap_note TEXT NOT NULL DEFAULT '',
   original_question_json TEXT NOT NULL DEFAULT '',
   semantic_version INTEGER NOT NULL DEFAULT 1,
   state_revision INTEGER NOT NULL DEFAULT 1,
   status TEXT NOT NULL DEFAULT 'active',
   merged_into_id TEXT NOT NULL DEFAULT '',
   personal_tag TEXT NOT NULL DEFAULT '',
   personal_note TEXT NOT NULL DEFAULT '',
   created_at TEXT NOT NULL,
   updated_at TEXT NOT NULL);
"""

def main(folder):
    path=folder/'demo.sqlite'
    def connect():
        db=sqlite3.connect(path)
        db.execute('PRAGMA foreign_keys=ON')
        return db
    db=connect()
    db.executescript(BASE)
    db.executescript(Path(__file__).with_name('study.sql').read_text('utf8'))
    db.execute("INSERT INTO sources(id,created_at,updated_at) VALUES('stats','t','t')")
    db.execute("INSERT INTO sessions(id,source_id,created_at,updated_at) VALUES('s','stats','t','t')")
    db.execute("INSERT INTO learning_targets(id,source_id,created_at,updated_at) VALUES('mean','stats','t','t')")
    db.execute("INSERT INTO study_notebook(target_id,target_version) VALUES('mean',1)")
    def event(i,role,body):
        content=json.dumps(dict(turn_id=i,text=body),ensure_ascii=False)
        db.execute("INSERT INTO events(id,session_id,event_type,payload_json,created_at) VALUES(?,'s',?,?,?)",
                   (role+i,'study_'+role,content,'t'))
    def send(i,q,a):
        with db:
            event(i,'student',q)
            db.execute("INSERT INTO study_turn(id,session_id,target_id,target_version,student_event,state) VALUES(?,'s','mean',1,?,'pending')",(i,'student'+i))
        with db:
            event(i,'teacher',a)
            db.execute("UPDATE study_turn SET state='done',teacher_event=? WHERE id=? AND state='pending'",('teacher'+i,i))
            db.execute("""INSERT INTO study_job(target_id,target_version,wanted_seq)
                          SELECT target_id,target_version,seq FROM study_turn WHERE id=?
                          ON CONFLICT(target_id,target_version) DO UPDATE SET wanted_seq=max(wanted_seq,excluded.wanted_seq)""",(i,))
    def observe(id_,turn,event,kind,quote,summary,replaces=None):
        db.execute("""INSERT INTO study_observation(id,turn_id,event_id,kind,quote,summary,replaces)
                       VALUES(?,?,?,?,?,?,?)""",(id_,turn,event,kind,quote,summary,replaces))
    def rejected(label,op):
        try:
            with db:
                op()
        except sqlite3.IntegrityError:
            print('OK',label)
            return
        raise AssertionError(label)
    send('1','我把总时间平分给五个人，按 2、3、3、4、48 算出 12。为什么不能报 12？','平均数 12，中位数 3。')
    send('2','抄错了，48 改成 58。请你替我重算。','现在平均数 14，中位数 3。')
    db.close()
    db=connect()
    assert db.execute("SELECT count(*) FROM events").fetchone()[0]==4
    assert db.execute("SELECT count(*),max(wanted_seq) FROM study_job").fetchone()==(1,2)
    print('OK reopen, two turns, four messages, one pending job')
    rejected('teacher demonstration cannot be a student method',lambda:observe('x','2','teacher2','method','平均数 14','I did it'))
    rejected('nonexistent quotation',lambda:observe('x','1','student1','method','我算出 14','invented'))
    rejected('wrong turn',lambda:observe('x','2','student1','method','算出 12','wrong turn'))
    rejected('duplicate finish',lambda:db.execute("UPDATE study_turn SET state='done' WHERE id='1'"))
    with db:
        db.execute("UPDATE study_notebook SET handwritten='我自己写的',revision=revision+1 WHERE target_id='mean' AND target_version=1")
    def apply(expected):
        with db:
            n=db.execute("""UPDATE study_notebook SET through_seq=2,revision=revision+1
                            WHERE target_id='mean' AND target_version=1 AND revision=? AND through_seq<2""",(expected,)).rowcount
            if not n:return False
            observe('m','1','student1','method','把总时间平分给五个人','用原数据算出 12')
            observe('q','1','student1','question','为什么不能报 12','典型值的选择')
            observe('d1','1','teacher1','demo','平均数 12','原始示范')
            observe('c','2','student2','correction','48 改成 58','学生更正')
            observe('d2','2','teacher2','demo','平均数 14，中位数 3','最新示范','d1')
            db.execute("UPDATE study_observation SET state='superseded' WHERE id='d1'")
            db.execute("INSERT INTO study_review(observation_id,state,reason) VALUES('q','open','换一个用途')")
            db.execute("DELETE FROM study_job WHERE target_id='mean' AND target_version=1 AND wanted_seq<=2")
            return True
    assert not apply(0)
    assert db.execute("SELECT count(*) FROM study_job").fetchone()[0]==1
    assert apply(1) and not apply(2)
    assert db.execute("SELECT handwritten FROM study_notebook").fetchone()[0]=='我自己写的'
    assert db.execute("SELECT id FROM study_observation WHERE state='active' AND kind='demo'").fetchall()==[('d2',)]
    assert db.execute("SELECT count(*) FROM events").fetchone()[0]==4
    print('OK stale write, retry, hand edit, latest correction and original message retention')
    with db:
        db.execute("UPDATE study_review SET state='hidden' WHERE observation_id='q'")
    assert db.execute("SELECT state FROM study_observation WHERE id='q'").fetchone()[0]=='active'
    assert db.execute("PRAGMA foreign_key_check").fetchall()==[]
    print('OK dismiss suggestion while retaining question')
    db.close()

if __name__=='__main__':
    if not __debug__:raise SystemExit('Run without -O')
    with tempfile.TemporaryDirectory(prefix='aporis-example-') as tmp:
        main(Path(tmp))
