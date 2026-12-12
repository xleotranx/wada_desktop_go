; Run z3 scripts/invariants.smt2. Each query negates a required property.
; All results must be unsat. These models cover arithmetic, not Go execution.
(set-logic QF_LIA)
(define-fun max2 ((x Int) (y Int)) Int (ite (> x y) x y))
(define-fun min2 ((x Int) (y Int)) Int (ite (< x y) x y))

; VTBuffer.CaptureText: history followed by the visible prefix through end.
; For each output position, the selected source index in the concatenation
; equals the corresponding index in its requested suffix.
(declare-const h Int)
(declare-const end Int)
(declare-const limit Int)
(declare-const i Int)
(assert (and (<= 0 h 10000) (<= 1 end 500) (<= 1 limit)))
(define-fun start () Int (max2 0 (- (+ h end) limit)))
(define-fun copied () Int (max2 0 (- h start)))
(define-fun firstRow () Int (max2 0 (- start h)))
(define-fun length () Int (+ copied (- end firstRow)))
(define-fun index () Int (ite (< i copied) (+ start i) (+ h firstRow (- i copied))))
(push)
(assert (not (and (<= 0 firstRow end)
                  (= length (min2 limit (+ h end)))
                  (=> (and (<= 0 i) (< i length))
                      (and (= index (+ start i)) (<= 0 index) (< index (+ h end)))))))
(check-sat)
(pop)

; CSI B/C: the column may be one past the last cell while wrap is pending.
; Bounding the distance before addition gives the ideal saturated result
; and keeps the intermediate sum representable even on 32-bit platforms.
(declare-const size Int)
(declare-const pos Int)
(declare-const distance Int)
(assert (and (<= 1 size 1000) (<= 0 pos size) (<= 1 distance)))
(define-fun sum () Int (+ pos (min2 size distance)))
(define-fun moved () Int (min2 (- size 1) sum))
(push)
(assert (not (and (<= 0 sum 2147483647) (<= 0 moved) (< moved size)
                  (= moved (min2 (- size 1) (+ pos distance))))))
(check-sat)
(pop)

; parseField: a stride larger than the maximum field value exits after
; one iteration, and the next value is always safe to add and larger.
(declare-const hi Int)
(declare-const v Int)
(declare-const step Int)
(assert (and (<= 0 v hi 59) (<= 1 step)))
(define-fun next () Int (+ v (min2 step (+ hi 1))))
(push)
(assert (not (and (< v next) (<= next 119)
                  (or (= next (+ v step)) (and (> next hi) (> (+ v step) hi))))))
(check-sat)
(pop)

; FetchTimeline: SQLite row-value comparison on non-null integer columns
; selects the same events as the previous per-epoch predicate.
(declare-const epoch Int)
(declare-const seq Int)
(declare-const cursorEpoch Int)
(declare-const cursorSeq Int)
(define-fun after () Bool (ite (= epoch cursorEpoch) (> seq cursorSeq) (> epoch cursorEpoch)))
(push)
(assert (distinct after (or (> epoch cursorEpoch) (and (= epoch cursorEpoch) (> seq cursorSeq)))))
(check-sat)
(pop)

; ReserveDelivery: one atomic reservation inserts or moves rejected to
; pending. In the absence of a separate rejection, a second caller loses.
; states 0 absent, 1 rejected, 2 pending, 3 accepted, 4 unknown.
(declare-const state Int)
(declare-const sameHash Bool)
(declare-const otherHash Bool)
(define-fun wins ((s Int) (matches Bool)) Bool (or (= s 0) (and (= s 1) matches)))
(define-fun updated () Int (ite (wins state sameHash) 2 state))
(push)
(assert (and (wins state sameHash) (wins updated otherHash)))
(check-sat)
(pop)

; fit: moving a hidden active tab a into the last visible slot k preserves
; every other tab's relative order. The inverse image of each original index
; is in bounds and distinct, so the finite permutation loses no tab.
(declare-const tabs Int)
(declare-const k Int)
(declare-const a Int)
(declare-const x Int)
(declare-const y Int)
(define-fun dest ((j Int)) Int (ite (= j a) k (ite (and (<= k j) (< j a)) (+ j 1) j)))
(push)
(assert (and (<= 0 k a) (< a tabs) (<= 0 x y) (< y tabs)))
(assert (not (and (= (dest a) k) (<= 0 (dest x)) (< (dest x) tabs)
                  (=> (< x y) (distinct (dest x) (dest y)))
                  (=> (and (< x y) (distinct x a) (distinct y a)) (< (dest x) (dest y))))))
(check-sat)
(pop)

; A normalized terminal dimension remains representable and saturation is
; idempotent on every signed input.
(declare-const dimension Int)
(define-fun normalize ((d Int)) Int (min2 65535 (max2 0 d)))
(assert (not (and (<= 0 (normalize dimension) 65535)
                  (= (normalize dimension) (normalize (normalize dimension))))))
(check-sat)
