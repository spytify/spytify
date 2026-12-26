---
layout: page
title: Donate
---

## Donate

Do you enjoy Spytify?

<p>
    <p>You can offer me:</p>
    <ul>
        <li>A coffee ☕ to keep me awake during those long nights of coding.</li>
        <li>A beer 🍺 to celebrate a new Spytify version that came out.</li>
        <li>More beers 🍻, to let me know that you love Spytify and you want me to keep working hard on it.</li>
    </ul>
    <p class="sponsor"><a class="btn -donate" href="{{ site.sponsors_url }}">♥ Sponsor on GitHub</a></p>
    <p>If you have a GitHub account, sponsor me there: GitHub takes no fee on sponsorships from personal accounts, so all of it reaches me. Otherwise, use the donation form below, which takes cards.</p>
    <p>Top donations will be added to the donors list using the full name you provided, it doesn't need to be your real name, and sponsors who choose private on GitHub are listed as Anonymous. Don't forget to leave me a message/comment, I love reading those!</p>
    <p><i style="font-size:80%">Transactions are handled by <a href="https://stripe.com/en-ca">Stripe online payments services</a>.  
    If you forgot to set your donation as anonymously before sending it, please <a href="https://www.github.com/jwallet/">email me</a> and I will remove your name from this page.</i></p>
</p>

<article class="donate">
    <section style="display:flex;flex-direction:column;">
        <script src="https://donorbox.org/widget.js" paypalExpress="false"></script><iframe allowpaymentrequest="" frameborder="0" height="900px" name="donorbox" scrolling="no" seamless="seamless" src="https://donorbox.org/embed/spytify" style="width: auto; max-height:none!important"></iframe>
    </section>
    <section>
        <h3>Generous Donors</h3>
        {%- comment -%}
            Jekyll reads every CSV value as text, so sort: 'donation' compared the amounts
            character by character and put "9.93" above "87.31". Sort by amount instead:
            each donor gets a key "<99999999999 minus the amount in cents>:<100000 plus its row>".
            The keys all have the same width, so sorting them as text puts the largest
            donation first and keeps the CSV's order among equal amounts.
        {%- endcomment -%}
        {%- assign donorKeys = "" | split: "" -%}
        {%- for donor in site.data.donors -%}
            {%- assign cents = donor.donation | times: 100 | round -%}
            {%- assign amountKey = 99999999999 | minus: cents -%}
            {%- assign rowKey = forloop.index0 | plus: 100000 -%}
            {%- capture donorKey %}{{ amountKey }}:{{ rowKey }}{% endcapture -%}
            {%- assign donorKeys = donorKeys | push: donorKey -%}
        {%- endfor -%}
        {%- assign donorKeys = donorKeys | sort -%}
        {%- assign sortedDonors = "" | split: "" -%}
        {%- for donorKey in donorKeys -%}
            {%- assign row = donorKey | split: ":" | last | minus: 100000 -%}
            {%- assign sortedDonors = sortedDonors | push: site.data.donors[row] -%}
        {%- endfor %}
        <ol>
            {% for donor in sortedDonors %}
                {% if forloop.index <= 1 %}
                    <li><span class="donor" style="color:#1E963C;font-size:120%"><strong>{{ donor.name }}</strong> - <em>${{ donor.donation}}</em></span></li>
                {% elsif forloop.index <= 3 %}
                    <li><span class="donor" style="font-size:110%"><strong>{{ donor.name }}</strong> - <em>${{ donor.donation}}</em></span></li>
                {% elsif forloop.index <= 10 %}
                    <li><span class="donor">{{ donor.name }} - <em>${{ donor.donation}}</em></span></li>
                {% endif %}
            {% endfor %}
        </ol>
        {% for donor in sortedDonors %}
            {% if forloop.index > 200 %}
                {% if forloop.last %}<span class="donor" style="font-size:70%;color:#ccc;">...</span>{% endif %}
            {% elsif forloop.index > 80 %}
                <span class="donor" title="${{ donor.donation }}" style="font-size:60%;color:#ccc;">{{ donor.name }}{% if forloop.last == false %},{% endif %}</span>
            {% elsif forloop.index > 40 %}
                <span class="donor" title="${{ donor.donation }}"  style="font-size:70%;color:#aaa;">{{ donor.name }}{% if forloop.last == false %},{% endif %}</span>
            {% elsif forloop.index > 20 %}
                <span class="donor" title="${{ donor.donation }}" style="font-size:80%;color:#888;">{{ donor.name }}{% if forloop.last == false %},{% endif %}</span>
            {% elsif forloop.index > 10 %}
                <span class="donor" title="${{ donor.donation }}" style="font-size:90%;color:#666;">{{ donor.name }}{% if forloop.last == false %},{% endif %}</span>
            {% endif %}
        {% else %}
            <pre>No Donors</pre>
        {% endfor %}
    </section>
</article>

## Comments

<section style="max-height:50vh;overflow-y:auto;">

{% for comment in site.data.comments %}

<blockquote>{{comment.quote}}
    <div style="text-align:right;font-size:90%;">- {{comment.name}}</div>
</blockquote>

{% endfor %}

</section>
