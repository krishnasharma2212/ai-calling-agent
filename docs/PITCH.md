# Clinic ko pitch kaise karein

Code free hai. Paisa *setup aur service* ka hai: clinic ka number connect karna, `clinic.json` bharna, calls check
karna, aur kuch galat ho toh theek karna. Ye script usi ke liye hai.

> Maths, guarantee nahi: 20 clinic × ₹2,000/mahina = ₹40,000/mahina. Pehla client dhoondhna tumhara kaam hai.

## Pehle ye taiyaar rakho (1 ghanta)

1. **Demo number**: agent ko apne Telnyx number pe chalao, `clinic.json` mein *usi clinic ka* naam, timing aur fees
   daal do (unke Google Maps page se). Jab doctor khud call karega aur AI unke clinic ka naam lega, wahi pitch hai.
2. **10 test calls** khud karo: booking, beech mein tokna, "doctor se baat karni hai", galat time, Sunday. Jo galat
   ho, `clinic.json` ke `faqs` / `extra_rules` mein theek karo.
3. **Price decide karo** (neeche).

## Kisko pitch karein

Jinke paas phone zyada aata hai aur receptionist kam hai: dentist, skin clinic, physiotherapist, eye clinic, chhote
nursing home, diagnostic lab. Shaam 7 baje ke baad unka number call karke dekho: agar koi nahi uthata, wahi tumhara
client hai.

## Walk-in script (2 minute)

> **Tum:** Namaste doctor sahab, 2 minute chahiye. Main local clinics ke liye AI phone assistant lagata hoon.
>
> Ek sawaal: raat ko ya jab reception busy hota hai, tab jo calls miss hoti hain, unka kya hota hai?
>
> *(Unko bolne do. Zyaadatar kahenge "wo dusre clinic chale jaate hain" ya "subah call back karte hain".)*
>
> **Tum:** Isi ke liye hai. Ek minute, aap khud call karke dekhiye. *(Demo number do. Unhe hi call karne do.)*
>
> *(AI unke clinic ke naam se uthayega, timing aur fees batayega, appointment book karega. Unhe beech mein tokne bolo.)*
>
> **Tum:** Ye Hindi mein baat karta hai, 24 ghante, aur pehli line mein khud batata hai ki ye AI hai, toh patient ko
> dhokha nahi lagta. Appointment seedha aapke calendar mein aata hai. Aapka number wahi rahega: bas busy hone pe ya
> raat ko call isko forward hogi.
>
> **Tum:** Ek mahina free try kijiye. Pasand aaye toh ₹2,000 mahina, aur call ka jo kharcha aata hai (lagbhag ₹1–2 per
> minute) wo bill mein alag, jitna use utna.

## WhatsApp message (agar milna mushkil ho)

```
Namaste Dr. <naam>, main <tumhara naam>, <shehar> se.
Maine aapke clinic ke liye ek AI phone assistant set kiya hai jo Hindi mein call uthata hai,
timing/fees batata hai aur appointment book karta hai, raat ko bhi.
Ek baar is number pe call karke sun lijiye: <demo number>
Pasand aaye toh 1 mahina free lagata hoon.
```

## Price (suggestion)

| | Kitna | Kyun |
|---|---|---|
| Pehla mahina | Free | Bharosa banta hai, aur tumhe asli calls se seekhne ko milta hai |
| Har mahina | ₹2,000 | Setup, `clinic.json` updates, calls check karna, problem fix karna |
| Call ka kharcha | Actual (~₹1–2/minute) | Gemini + phone minutes. Ye kabhi apni jeb se mat do |

Badi clinic ya 3+ doctors: ₹3,000–5,000/mahina bolo. Companies yahi setup ₹50,000 + ₹5,000/mahina tak mein bechti hain;
tumhara price kam hai kyunki code free hai.

## Sawaal jo aayenge

**"Patient ko AI se baat karna ajeeb lagega."**
Pehli line mein wo khud batata hai ki AI hai. Aur jo insaan se baat karna chahe, use staff ko transfer kar deta hai
(`human_number`). Ek hafte ke bookings saath mein dekh lete hain.

**"Galat appointment book kar diya toh?"**
Sirf clinic ke timing mein aur khaali slot mein book karta hai, calendar check karke. Har booking `bookings.csv` aur
calendar dono mein hoti hai; pehle hafte roz shaam ko check kar lena.

**"Medical sawaal pooche toh?"**
Wo medical advice nahi deta. "Doctor visit pe dekhenge" bolta hai, aur emergency mein 112 ya hospital bolta hai.

**"Hamara number badalna padega?"**
Nahi. Busy / no-answer pe call forwarding on karni hai, bas.

**"Data kahan jaata hai?"**
Booking aapke Google Calendar mein. Baaki naam/number sirf aapke server pe. Hum kisi ko nahi dete.

## Kya mat karna

- AI se **cold calls** mat karwana (logon ko bina pooche call). Ye code sirf aane wali calls uthata hai, aur waisa hi
  rakho: TRAI ke rules hain.
- "Guaranteed itne patient badhenge" mat bolna. Bolo: "jo calls miss hoti thi, wo ab uthengi."
- AI ko insaan bata ke mat bechna. Pehli line wali disclosure mat hatana.
