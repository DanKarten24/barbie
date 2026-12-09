package main
import("context";"database/sql";"fmt";"log";"net/http";"strconv";"time")

func recordAlert(db *sql.DB,id int64,component,detail string){
 ctx,cancel:=context.WithTimeout(context.Background(),2*time.Second);defer cancel()
 if _,err:=db.ExecContext(ctx,"INSERT INTO app_alerts(tenant_id,component,detail) VALUES($1,$2,$3)",id,component,detail);err!=nil{log.Printf("alert persistence failed tenant=%d component=%s",id,component)}
}
type statusWriter struct{http.ResponseWriter;status int}
func(w *statusWriter)Unwrap()http.ResponseWriter{return w.ResponseWriter}
func(w *statusWriter)WriteHeader(n int){if w.status==0{w.status=n};w.ResponseWriter.WriteHeader(n)}
func watchTenant(db *sql.DB,id int64,w http.ResponseWriter,r *http.Request,next func(http.ResponseWriter)){
 out:=&statusWriter{ResponseWriter:w}
 defer func(){
 if v:=recover();v!=nil{recordAlert(db,id,r.Pattern,"Внутренняя ошибка приложения");panic(v)}
 if out.status>=400{recordAlert(db,id,r.Pattern,fmt.Sprintf("HTTP %d · %s",out.status,http.StatusText(out.status)))}
 }()
 next(out)
}

type alertRow struct{Time,Component,Detail,Trace,Outcome string}
const alertQuery=`
WITH events AS (
 SELECT created_at,request_id,ord,e,
 bool_or(e->>'Result'='ok') OVER (PARTITION BY request_id,conversation_id,login,e->>'Component' ORDER BY ord ROWS BETWEEN 1 FOLLOWING AND UNBOUNDED FOLLOWING) recovered
 FROM pilot_turns CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(turn->'Events')='array' THEN turn->'Events' ELSE '[]' END) WITH ORDINALITY a(e,ord)
 WHERE tenant_id=$1
)
SELECT to_char(t AT TIME ZONE 'Europe/Moscow','DD.MM.YYYY HH24:MI:SS'),c,d,tr,result,model,attempt,coalesce(recovered,false)
FROM (
 SELECT created_at t,component c,detail d,'' tr,'' result,'' model,'' attempt,false recovered,id ord FROM app_alerts WHERE tenant_id=$1
 UNION ALL
 SELECT created_at,e->>'Component',coalesce(e->>'Reason',''),request_id,e->>'Result',coalesce(e->>'Model',''),coalesce(e->>'Attempt',''),recovered,ord
 FROM events WHERE e->>'Result'='error' OR (e->>'Result'<>'ok' AND (e ? 'Model' OR e->>'Component'='YCLIENTS' OR e ? 'Tokens'))
) a ORDER BY t DESC,tr,ord DESC LIMIT 51 OFFSET $2`
func showAlerts(db *sql.DB)func(http.ResponseWriter,*http.Request,tenant,account){
 return func(w http.ResponseWriter,r *http.Request,t tenant,u account){
 w.Header().Set("Cache-Control","no-store")
 offset,_:=strconv.Atoi(r.URL.Query().Get("offset"));offset=max(offset,0)
 rows,err:=db.QueryContext(r.Context(),alertQuery,t.ID,offset)
 fail:=func(){http.Error(w,"Журнал недоступен",503)}
 if err!=nil{fail();return};defer rows.Close()
 p:=panelPage{Alerts:true,Admin:true,Login:u.Login}
 for rows.Next(){
 var a alertRow;var result,model,n string;var recovered bool
 if rows.Scan(&a.Time,&a.Component,&a.Detail,&a.Trace,&result,&model,&n,&recovered)!=nil{fail();return}
 if len(p.Rows)==50{p.Next=offset+50;break}
 if result!=""{
 reason:=a.Detail
 a.Detail=(pilotEvent{Component:a.Component,Reason:reason,Result:result}).Explanation()
 if reason!=""{a.Detail+=" · "+reason};if result=="error" && debugReasons[reason]==""{a.Detail="Ошибка обработки · "+reason}
 if model!=""{a.Component+=" · "+model}
 if n!=""{a.Outcome="Попытка "+n}
 if recovered && n!=""{a.Outcome+=" · Повтор помог"}
 }
 p.Rows=append(p.Rows,a)
 }
 if rows.Err()!=nil{fail();return}
 renderPanel(w,"panel.html",200,p)
 }
}